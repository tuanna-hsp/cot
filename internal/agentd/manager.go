package agentd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/tuanna-hsp/cot/internal/proto"
)

// ErrNotFound is returned for unknown sessions.
var ErrNotFound = errors.New("session not found")

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Manager owns the sessions of one sandbox.
type Manager struct {
	Dir string // outbox directory; "" keeps events in memory only
	// Prepare, if set, adjusts start requests (tests run harnesses locally).
	Prepare func(*proto.StartSessionReq)
	// ToolAddr and ToolCommand reach cot's own MCP server; empty means the
	// defaults of a sandbox.
	ToolAddr    string
	ToolCommand []string

	mu       sync.Mutex
	sessions map[string]*Session
}

// NewManager loads outboxes left by a previous agent process. Their harnesses
// are gone, so they are marked ended; cotd drains them and may start a new
// session that resumes the provider session.
func NewManager(dir string) (*Manager, error) {
	m := &Manager{Dir: dir, sessions: map[string]*Session{}}
	if dir == "" {
		return m, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if !idRe.MatchString(id) {
			continue
		}
		s, err := m.recover(id)
		if err != nil {
			return nil, fmt.Errorf("recover session %s: %w", id, err)
		}
		if s.Drained() {
			m.removeFiles(id)
			continue
		}
		m.sessions[id] = s
	}
	return m, nil
}

func (m *Manager) newSession(id, harness string) *Session {
	return &Session{ID: id, Harness: harness, state: StateStarting, subs: map[chan proto.Event]struct{}{}, perms: map[string]chan proto.PermissionReq{}, dir: m.Dir}
}

func (m *Manager) recover(id string) (*Session, error) {
	s := m.newSession(id, "")
	if b, err := os.ReadFile(filepath.Join(m.Dir, id+".ack")); err == nil {
		s.acked, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	s.lastSeq = s.acked
	f, err := os.Open(filepath.Join(m.Dir, id+".jsonl"))
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	ended := false
	for sc.Scan() {
		var ev proto.Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Seq == 0 {
			continue // torn final line after a crash
		}
		if ev.Seq > s.lastSeq {
			s.lastSeq = ev.Seq
		}
		if ev.Seq > s.acked {
			s.outbox = append(s.outbox, ev)
		}
		ended = ev.Kind == proto.KindSessionEnded
	}
	f.Close()
	if err := sc.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if err := s.rewriteLocked(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if !ended {
		s.emitLocked(proto.KindSessionEnded, map[string]string{"error": "the sandbox agent restarted"}, true)
	}
	s.state = StateEnded
	s.mu.Unlock()
	return s, nil
}

func (m *Manager) removeFiles(id string) {
	for _, ext := range []string{".jsonl", ".ack", ".jsonl.tmp"} {
		_ = os.Remove(filepath.Join(m.Dir, id+ext))
	}
}

// Start creates and starts a session.
func (m *Manager) Start(req proto.StartSessionReq) (*Session, error) {
	if !idRe.MatchString(req.ID) {
		return nil, fmt.Errorf("invalid session id %q", req.ID)
	}
	if m.Prepare != nil {
		m.Prepare(&req)
	}
	if req.Cwd == "" {
		req.Cwd = "/"
	}
	m.mu.Lock()
	if _, ok := m.sessions[req.ID]; ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("session %s already exists", req.ID)
	}
	s := m.newSession(req.ID, req.Harness)
	m.sessions[req.ID] = s
	m.mu.Unlock()
	if m.Dir != "" {
		f, err := os.OpenFile(filepath.Join(m.Dir, req.ID+".jsonl"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			m.drop(req.ID)
			return nil, err
		}
		s.file = f
	}
	m.withTools(s, &req)
	if err := s.start(req); err != nil {
		s.emit(proto.KindSystemNotice, proto.TextPayload{Text: err.Error(), Level: "error"}, true)
		s.emit(proto.KindSessionEnded, map[string]string{"error": err.Error()}, true)
		s.setState(StateEnded)
	}
	return s, nil
}

func (m *Manager) drop(id string) {
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()
}

// Get returns a session.
func (m *Manager) Get(id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	return s, nil
}

// List returns all sessions.
func (m *Manager) List() []proto.SessionInfo {
	m.mu.Lock()
	ss := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		ss = append(ss, s)
	}
	m.mu.Unlock()
	out := make([]proto.SessionInfo, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Ack acknowledges events and forgets fully drained ended sessions.
func (m *Manager) Ack(id string, seq int64) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	if err := s.Ack(seq); err != nil {
		return err
	}
	if s.Drained() {
		s.mu.Lock()
		if s.file != nil {
			s.file.Close()
			s.file = nil
		}
		for ch := range s.subs {
			close(ch)
			delete(s.subs, ch)
		}
		s.mu.Unlock()
		m.drop(id)
		if m.Dir != "" {
			m.removeFiles(id)
		}
	}
	return nil
}

// StopAll stops every harness (agent shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		s.Stop()
	}
}
