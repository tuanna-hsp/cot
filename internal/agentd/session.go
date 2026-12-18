// Package agentd is the session runtime of cot-agent: it runs ACP
// harnesses inside the sandbox, normalizes their output into proto.Events and
// keeps durable events in an on-disk outbox until cotd acknowledges them.
package agentd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp"
	"github.com/tuanna-hsp/cot/internal/proto"
)

// Session states.
const (
	StateStarting = "starting"
	StateIdle     = "idle"
	StateRunning  = "running"
	StateWaiting  = "waiting_permission"
	StateEnded    = "ended"
)

// ErrBusy is returned when a turn is already running.
var ErrBusy = errors.New("a turn is already running")

// ErrEnded is returned for operations on a finished session.
var ErrEnded = errors.New("session has ended")

// Session is one harness process and its event outbox.
type Session struct {
	ID      string
	Harness string

	mu         sync.Mutex
	state      string
	providerID string
	lastSeq    int64
	acked      int64
	outbox     []proto.Event // durable events with seq > acked
	subs       map[chan proto.Event]struct{}
	file       *os.File
	dir        string
	msgBuf     strings.Builder
	thoughtBuf strings.Builder
	perms      map[string]chan proto.PermissionReq // request id -> answer (no option = cancelled)
	env        *proto.EnvironmentInfo              // the session's environment, for cot's own tools
	toolToken  string                              // authenticates cot's own MCP server
	loading    bool
	images     bool                // the harness accepts images
	usage      *proto.UsagePayload // latest, not yet stored durably
	quota      string              // the last quota pools passed on
	stopped    bool                // Stop was called: the exit is no error

	conn   *acp.Conn
	cmd    *exec.Cmd
	stderr *tailBuffer
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Info returns a snapshot of the session.
func (s *Session) Info() proto.SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.SessionInfo{ID: s.ID, Harness: s.Harness, State: s.state, ProviderSessionID: s.providerID, LastSeq: s.lastSeq}
}

func (s *Session) setState(st string) {
	s.mu.Lock()
	if s.state != StateEnded {
		s.state = st
	}
	s.mu.Unlock()
}

// emit records an event. Durable events get the next seq and are appended to
// the outbox file before being published.
func (s *Session) emit(kind string, payload any, durable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(kind, payload, durable)
}

func (s *Session) emitLocked(kind string, payload any, durable bool) {
	if durable && kind != proto.KindAgentMessage && kind != proto.KindAgentThought {
		s.flushLocked()
	}
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		raw = b
	}
	ev := proto.Event{TS: now(), Kind: kind, Payload: raw}
	if durable {
		s.lastSeq++
		ev.Seq = s.lastSeq
		s.outbox = append(s.outbox, ev)
		if s.file != nil {
			b, _ := json.Marshal(ev)
			_, _ = s.file.Write(append(b, '\n'))
		}
	}
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Slow subscriber: drop it; it reconnects from its last seq.
			close(ch)
			delete(s.subs, ch)
		}
	}
}

// flushLocked turns buffered message/thought chunks into durable events.
func (s *Session) flushLocked() {
	if s.thoughtBuf.Len() > 0 {
		t := s.thoughtBuf.String()
		s.thoughtBuf.Reset()
		s.emitLocked(proto.KindAgentThought, proto.TextPayload{Text: t}, true)
	}
	if s.msgBuf.Len() > 0 {
		t := s.msgBuf.String()
		s.msgBuf.Reset()
		s.emitLocked(proto.KindAgentMessage, proto.TextPayload{Text: t}, true)
	}
}

func (s *Session) flush() {
	s.mu.Lock()
	s.flushLocked()
	s.mu.Unlock()
}

// Subscribe returns durable events after `after` plus a live channel. The
// channel is closed if the subscriber falls behind or the session is dropped.
func (s *Session) Subscribe(after int64) ([]proto.Event, chan proto.Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var backlog []proto.Event
	for _, e := range s.outbox {
		if e.Seq > after {
			backlog = append(backlog, e)
		}
	}
	ch := make(chan proto.Event, 4096)
	s.subs[ch] = struct{}{}
	return backlog, ch, func() {
		s.mu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.mu.Unlock()
	}
}

// Ack drops durable events up to seq and compacts the outbox file.
func (s *Session) Ack(seq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= s.acked {
		return nil
	}
	if seq > s.lastSeq {
		seq = s.lastSeq
	}
	s.acked = seq
	i := 0
	for i < len(s.outbox) && s.outbox[i].Seq <= seq {
		i++
	}
	s.outbox = append([]proto.Event(nil), s.outbox[i:]...)
	if s.dir == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Join(s.dir, s.ID+".ack"), []byte(strconv.FormatInt(seq, 10)), 0o600); err != nil {
		return err
	}
	return s.rewriteLocked()
}

func (s *Session) rewriteLocked() error {
	tmp := filepath.Join(s.dir, s.ID+".jsonl.tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, e := range s.outbox {
		b, _ := json.Marshal(e)
		_, _ = w.Write(append(b, '\n'))
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, s.ID+".jsonl")); err != nil {
		f.Close()
		return err
	}
	if s.file != nil {
		s.file.Close()
	}
	// Keep appending to the compacted file.
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		return err
	}
	s.file = f
	return nil
}

// Drained reports whether the session ended and everything was acknowledged.
func (s *Session) Drained() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == StateEnded && s.acked >= s.lastSeq
}

// ---------------------------------------------------------------------------
// Harness lifecycle

func harnessEnv(uid uint32, extra map[string]string) []string {
	home := "/root"
	name := "root"
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil {
		home, name = u.HomeDir, u.Username
	}
	env := map[string]string{
		"HOME": home, "USER": name, "LOGNAME": name, "LANG": "C.UTF-8", "TERM": "dumb",
		"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	if home != "/root" {
		env["PATH"] = home + "/.local/bin:" + env["PATH"]
	}
	for k, v := range extra {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func credential(uid uint32) (*syscall.Credential, error) {
	if uint32(os.Getuid()) == uid {
		return nil, nil
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return nil, err
	}
	gid, _ := strconv.ParseUint(u.Gid, 10, 32)
	cred := &syscall.Credential{Uid: uid, Gid: uint32(gid)}
	if ids, err := u.GroupIds(); err == nil {
		for _, g := range ids {
			if n, err := strconv.ParseUint(g, 10, 32); err == nil {
				cred.Groups = append(cred.Groups, uint32(n))
			}
		}
	}
	return cred, nil
}

// start launches the harness and runs the ACP handshake.
func (s *Session) start(req proto.StartSessionReq) error {
	if len(req.Command) == 0 {
		return errors.New("empty harness command")
	}
	cmd := exec.Command(req.Command[0], req.Command[1:]...)
	cmd.Dir = req.Cwd
	cmd.Env = harnessEnv(req.UID, req.Env)
	cred, err := credential(req.UID)
	if err != nil {
		return fmt.Errorf("harness user: %w", err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	s.stderr = &tailBuffer{max: 4096}
	cmd.Stderr = s.stderr
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("%s is not installed here. Add the agent in Settings → Environments, take a new snapshot, and start a new session", req.Command[0])
		}
		return fmt.Errorf("start %s: %w", req.Command[0], err)
	}
	s.cmd = cmd
	s.conn = acp.NewConn(stdout, stdin, s.handle)
	go s.wait()
	go s.handshake(req)
	return nil
}

func (s *Session) wait() {
	err := s.cmd.Wait()
	<-s.conn.Done()
	s.mu.Lock()
	for id, ch := range s.perms {
		close(ch)
		delete(s.perms, id)
	}
	stopped := s.stopped
	s.mu.Unlock()
	payload := map[string]any{"exit_code": s.cmd.ProcessState.ExitCode()}
	if stopped {
		err = nil // killed on purpose
	}
	if err != nil {
		payload["error"] = err.Error()
	}
	if tail := strings.TrimSpace(s.stderr.String()); tail != "" && s.cmd.ProcessState.ExitCode() != 0 && !stopped {
		payload["stderr"] = tail
	}
	s.emit(proto.KindSessionEnded, payload, true)
	s.setState(StateEnded)
	s.mu.Lock()
	s.state = StateEnded
	s.mu.Unlock()
}

func (s *Session) handshake(req proto.StartSessionReq) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	fail := func(stage string, err error) {
		msg := fmt.Sprintf("%s failed: %v", stage, err)
		var ae *acp.Error
		if errors.As(err, &ae) && ae.Code == acp.CodeAuthRequired {
			msg = fmt.Sprintf("%s needs credentials: see Settings → Credentials (%v)", req.Harness, err)
		} else if stage == "session/new" {
			msg += "\nIf you connected a key for this agent, check in Settings → Credentials that it is still valid."
		}
		if tail := strings.TrimSpace(s.stderr.String()); tail != "" {
			msg += "\n" + tail
		}
		s.emit(proto.KindSystemNotice, proto.TextPayload{Text: msg, Level: "error"}, true)
		s.Stop()
	}
	var init struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
			MCP         struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
			SessionCapabilities struct {
				AdditionalDirectories json.RawMessage `json:"additionalDirectories"`
			} `json:"sessionCapabilities"`
			Quota json.RawMessage `json:"quota"` // quota/status and quota/status_update
		} `json:"agentCapabilities"`
		AgentInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	err := s.conn.Call(ctx, "initialize", map[string]any{
		"protocolVersion": acp.ProtocolVersion,
		"clientCapabilities": map[string]any{
			"fs":       map[string]bool{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]string{"name": "cot", "version": "1"},
	}, &init)
	if err != nil {
		fail("initialize", err)
		return
	}
	var sess struct {
		SessionID string          `json:"sessionId"`
		Modes     json.RawMessage `json:"modes"`
		Config    json.RawMessage `json:"configOptions"`
	}
	mcp, skipped := mcpServers(req.MCPServers, req.Env, init.AgentCapabilities.MCP.HTTP)
	if len(skipped) > 0 {
		s.emit(proto.KindSystemNotice, proto.TextPayload{Level: "warn",
			Text: "Some MCP servers are left out of this session:\n" + strings.Join(skipped, "\n")}, true)
	}
	params := func() map[string]any {
		p := map[string]any{"cwd": req.Cwd, "mcpServers": mcp}
		if dirs := init.AgentCapabilities.SessionCapabilities.AdditionalDirectories; len(req.AdditionalDirs) > 0 && len(dirs) > 0 && string(dirs) != "null" {
			p["additionalDirectories"] = req.AdditionalDirs
		}
		return p
	}
	// A saved login goes first: the key is only used if the harness has none.
	open := func(method string, p map[string]any) error {
		err := s.conn.Call(ctx, method, p, &sess)
		var ae *acp.Error
		if req.AuthMethod == "" || !errors.As(err, &ae) || ae.Code != acp.CodeAuthRequired {
			return err
		}
		if err := s.conn.Call(ctx, "authenticate", map[string]any{"methodId": req.AuthMethod}, nil); err != nil {
			return err
		}
		return s.conn.Call(ctx, method, p, &sess)
	}
	resumed := false
	if req.ProviderSessionID != "" && init.AgentCapabilities.LoadSession {
		s.mu.Lock()
		s.loading = true
		s.mu.Unlock()
		p := params()
		p["sessionId"] = req.ProviderSessionID
		err = open("session/load", p)
		s.mu.Lock()
		s.loading = false
		s.mu.Unlock()
		if err == nil {
			sess.SessionID, resumed = req.ProviderSessionID, true
		} else {
			s.emit(proto.KindSystemNotice, proto.TextPayload{Text: "could not resume the previous conversation; starting a new one: " + err.Error(), Level: "warn"}, true)
		}
	} else if req.ProviderSessionID != "" {
		s.emit(proto.KindSystemNotice, proto.TextPayload{Text: req.Harness + " cannot resume conversations; starting a new one in this thread", Level: "warn"}, true)
	}
	if !resumed {
		if err := open("session/new", params()); err != nil {
			fail("session/new", err)
			return
		}
	}
	s.mu.Lock()
	s.images = init.AgentCapabilities.PromptCapabilities.Image
	s.providerID = sess.SessionID
	s.mu.Unlock()
	sess.Config = s.applyConfig(ctx, sess.SessionID, sess.Config, req.Config)
	var before struct {
		Current string `json:"currentModeId"`
	}
	_ = json.Unmarshal(sess.Modes, &before)
	sess.Modes = s.applyMode(ctx, sess.SessionID, sess.Modes, req.ModeID)
	sess.Config = syncMode(sess.Config, sess.Modes)
	s.emit(proto.KindSessionStarted, proto.SessionStartedPayload{
		ProviderSessionID: sess.SessionID, AgentName: init.AgentInfo.Name, AgentVersion: init.AgentInfo.Version,
		Modes: sess.Modes, DefaultModeID: before.Current, Config: sess.Config, Resumed: resumed,
	}, true)
	s.setState(StateIdle)
	if q := init.AgentCapabilities.Quota; len(q) > 0 && string(q) != "null" {
		go s.readQuota()
	}
}

// readQuota asks the harness for the account's limits once; it pushes later
// changes itself with quota/status_update.
func (s *Session) readQuota() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var res json.RawMessage
	if err := s.conn.Call(ctx, "quota/status", map[string]any{}, &res); err == nil {
		s.onQuota(res)
	}
}

// onQuota passes on a quota snapshot that differs from the last one.
func (s *Session) onQuota(raw json.RawMessage) {
	var q proto.QuotaPayload
	if json.Unmarshal(raw, &q) != nil || len(q.Pools) == 0 || string(q.Pools) == "null" {
		return
	}
	s.mu.Lock()
	same := s.quota == string(q.Pools)
	s.quota = string(q.Pools)
	s.mu.Unlock()
	if !same {
		s.emit(proto.KindQuota, q, true)
	}
}

// configOption is the part of an ACP config option needed to apply choices.
type configOption struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Current  json.RawMessage `json:"currentValue"`
}

// applyConfig sets the user's choices that differ from the current values and
// returns the resulting options. The model goes first: it decides which other
// options exist. A choice the harness no longer offers is only reported.
func (s *Session) applyConfig(ctx context.Context, sid string, cur json.RawMessage, want map[string]string) json.RawMessage {
	parse := func() (opts []configOption) {
		_ = json.Unmarshal(cur, &opts)
		return opts
	}
	var ids []string
	for _, o := range parse() {
		if _, ok := want[o.ID]; ok && o.Category == "model" {
			ids = append([]string{o.ID}, ids...)
		} else if ok {
			ids = append(ids, o.ID)
		}
	}
	for _, id := range ids {
		for _, o := range parse() {
			var v string
			if o.ID != id || json.Unmarshal(o.Current, &v) != nil || v == want[id] {
				continue
			}
			next, err := s.callConfig(ctx, sid, id, want[id])
			if err != nil {
				s.emit(proto.KindSystemNotice, proto.TextPayload{Text: fmt.Sprintf("could not set %s to %s: %v", id, want[id], err), Level: "warn"}, true)
			} else if len(next) > 0 {
				cur = next
			}
			break
		}
	}
	return cur
}

// syncMode copies the current mode into the config options, where some
// harnesses repeat it: the options were read before the mode was applied.
func syncMode(config, modes json.RawMessage) json.RawMessage {
	var m struct {
		Current string `json:"currentModeId"`
	}
	var opts []map[string]any
	if json.Unmarshal(modes, &m) != nil || m.Current == "" || json.Unmarshal(config, &opts) != nil {
		return config
	}
	changed := false
	for _, o := range opts {
		if o["category"] == "mode" && o["currentValue"] != m.Current {
			o["currentValue"], changed = m.Current, true
		}
	}
	if !changed {
		return config
	}
	b, err := json.Marshal(opts)
	if err != nil {
		return config
	}
	return b
}

func (s *Session) callConfig(ctx context.Context, sid, id, value string) (json.RawMessage, error) {
	var res struct {
		Config json.RawMessage `json:"configOptions"`
	}
	err := s.conn.Call(ctx, "session/set_config_option", map[string]string{"sessionId": sid, "configId": id, "value": value}, &res)
	if string(res.Config) == "null" {
		res.Config = nil
	}
	return res.Config, err
}

func (s *Session) applyMode(ctx context.Context, sid string, cur json.RawMessage, want string) json.RawMessage {
	var m struct {
		Current   string            `json:"currentModeId"`
		Available []json.RawMessage `json:"availableModes"`
	}
	if want == "" || json.Unmarshal(cur, &m) != nil || m.Current == want {
		return cur
	}
	if err := s.conn.Call(ctx, "session/set_mode", map[string]string{"sessionId": sid, "modeId": want}, nil); err != nil {
		s.emit(proto.KindSystemNotice, proto.TextPayload{Text: fmt.Sprintf("could not switch to mode %s: %v", want, err), Level: "warn"}, true)
		return cur
	}
	m.Current = want
	b, _ := json.Marshal(map[string]any{"currentModeId": m.Current, "availableModes": m.Available})
	return b
}

// SetConfig changes a harness config option.
func (s *Session) SetConfig(id, value string) error {
	s.mu.Lock()
	sid, st := s.providerID, s.state
	s.mu.Unlock()
	if st == StateEnded {
		return ErrEnded
	}
	if sid == "" {
		return errors.New("session is still starting")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opts, err := s.callConfig(ctx, sid, id, value)
	if err != nil {
		return err
	}
	if len(opts) > 0 {
		s.emit(proto.KindConfigUpdated, proto.ConfigPayload{Options: opts}, true)
	}
	return nil
}

// storeUsage makes the latest usage report durable.
func (s *Session) storeUsage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage != nil {
		s.emitLocked(proto.KindUsage, s.usage, true)
		s.usage = nil
	}
}

// Stop kills the harness.
func (s *Session) Stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
		go func(p *os.Process) {
			time.Sleep(3 * time.Second)
			_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
		}(s.cmd.Process)
	}
}

// ---------------------------------------------------------------------------
// Turns

// Prompt starts a turn and returns once it is accepted.
func (s *Session) Prompt(req proto.PromptReq) error {
	blocks := []map[string]any{}
	if req.Text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": req.Text})
	}
	for _, i := range req.Images {
		blocks = append(blocks, map[string]any{"type": "image", "mimeType": i.MimeType, "data": i.Data})
	}
	s.mu.Lock()
	if len(req.Images) > 0 && !s.images && s.state == StateIdle {
		s.mu.Unlock()
		return errors.New("this agent does not accept images")
	}
	switch s.state {
	case StateEnded:
		s.mu.Unlock()
		return ErrEnded
	case StateRunning, StateWaiting:
		s.mu.Unlock()
		return ErrBusy
	case StateStarting:
		s.mu.Unlock()
		return errors.New("session is still starting")
	}
	s.state = StateRunning
	sid := s.providerID
	s.mu.Unlock()
	s.emit(proto.KindTurnStarted, nil, true)
	go func() {
		var res struct {
			StopReason string `json:"stopReason"`
		}
		err := s.conn.Call(context.Background(), "session/prompt", map[string]any{
			"sessionId": sid,
			"prompt":    blocks,
		}, &res)
		s.flush()
		s.storeUsage()
		// Both at once: cotd may send the next prompt as soon as it knows.
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.state != StateEnded {
			s.state = StateIdle
		}
		if err != nil {
			p := proto.TurnPayload{Error: err.Error()}
			var ae *acp.Error
			if errors.As(err, &ae) {
				p.Code, p.Data = ae.Code, ae.Data
				if ae.Code == acp.CodeQuotaExceeded {
					p.Error = ae.Message // the agent's own words, such as when it resets
				}
			}
			s.emitLocked(proto.KindTurnFailed, p, true)
		} else {
			s.emitLocked(proto.KindTurnCompleted, proto.TurnPayload{StopReason: res.StopReason}, true)
		}
	}()
	return nil
}

// Cancel cancels the running turn and any pending permission requests.
func (s *Session) Cancel() error {
	s.mu.Lock()
	sid := s.providerID
	for id := range s.perms {
		s.settleLocked(proto.PermissionReq{RequestID: id})
	}
	s.mu.Unlock()
	if s.conn == nil {
		return ErrEnded
	}
	return s.conn.Notify("session/cancel", map[string]string{"sessionId": sid})
}

// ResolvePermission answers a pending permission request.
func (s *Session) ResolvePermission(req proto.PermissionReq) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Environment != nil {
		s.env = req.Environment
	}
	if !s.settleLocked(req) {
		return fmt.Errorf("no pending permission request %q", req.RequestID)
	}
	return nil
}

// settleLocked ends a permission request; no option means cancelled. State and
// event change before the agent hears of it: afterwards it may end the turn at
// any moment, and a late change would mark the finished session as running.
func (s *Session) settleLocked(ans proto.PermissionReq) bool {
	ch, ok := s.perms[ans.RequestID]
	if !ok {
		return false
	}
	delete(s.perms, ans.RequestID)
	if s.state == StateWaiting {
		s.state = StateRunning
	}
	outcome := "selected"
	if ans.OptionID == "" {
		outcome = "cancelled"
	}
	s.emitLocked(proto.KindPermissionRes, proto.PermissionResolvedPayload{RequestID: ans.RequestID, OptionID: ans.OptionID, Outcome: outcome}, true)
	ch <- ans
	return true
}

// SetMode switches the harness mode.
func (s *Session) SetMode(modeID string) error {
	s.mu.Lock()
	sid := s.providerID
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.conn.Call(ctx, "session/set_mode", map[string]string{"sessionId": sid, "modeId": modeID}, nil); err != nil {
		return err
	}
	s.emit(proto.KindModeChanged, map[string]string{"mode_id": modeID}, true)
	return nil
}

// handle serves requests and notifications from the harness.
func (s *Session) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/update":
		var n struct {
			Update json.RawMessage `json:"update"`
		}
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, nil
		}
		s.onUpdate(n.Update)
		return nil, nil
	case "session/request_permission":
		return s.onPermission(ctx, params)
	case "quota/status_update":
		s.onQuota(params)
		return nil, nil
	}
	return nil, &acp.Error{Code: acp.CodeMethodNotFound, Message: "method not supported by cot: " + method}
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type rawToolContent struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
	Path    string          `json:"path"`
	OldText *string         `json:"oldText"`
	NewText string          `json:"newText"`
}

type rawTool struct {
	ToolCallID string            `json:"toolCallId"`
	Title      *string           `json:"title"`
	Kind       *string           `json:"kind"`
	Status     *string           `json:"status"`
	Content    []rawToolContent  `json:"content"`
	Locations  []json.RawMessage `json:"locations"`
	RawInput   json.RawMessage   `json:"rawInput"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (t rawTool) payload() proto.ToolPayload {
	out := proto.ToolPayload{ToolCallID: t.ToolCallID, Title: str(t.Title), Kind: str(t.Kind), Status: str(t.Status), Locations: t.Locations}
	if len(t.RawInput) > 0 && string(t.RawInput) != "null" && len(t.RawInput) < 16<<10 {
		out.RawInput = t.RawInput
	}
	for _, c := range t.Content {
		switch c.Type {
		case "diff":
			out.Content = append(out.Content, proto.ToolContent{Type: "diff", Path: c.Path, OldText: c.OldText, NewText: c.NewText})
		case "content":
			var b contentBlock
			if json.Unmarshal(c.Content, &b) == nil && b.Type == "text" {
				out.Content = append(out.Content, proto.ToolContent{Type: "text", Text: b.Text})
			} else {
				out.Content = append(out.Content, proto.ToolContent{Type: "other"})
			}
		default:
			out.Content = append(out.Content, proto.ToolContent{Type: c.Type})
		}
	}
	return out
}

func (s *Session) onUpdate(raw json.RawMessage) {
	var u struct {
		SessionUpdate string          `json:"sessionUpdate"`
		Content       json.RawMessage `json:"content"`
		Entries       json.RawMessage `json:"entries"`
		CurrentModeID string          `json:"currentModeId"`
		Commands      json.RawMessage `json:"availableCommands"`
		ConfigOptions json.RawMessage `json:"configOptions"`
		Used          int64           `json:"used"`
		Size          int64           `json:"size"`
		Cost          json.RawMessage `json:"cost"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return
	}
	s.mu.Lock()
	loading := s.loading
	s.mu.Unlock()
	// A resumed session replays its history, which is already stored.
	switch u.SessionUpdate {
	case "available_commands_update", "config_option_update", "usage_update":
	default:
		if loading {
			return
		}
	}
	switch u.SessionUpdate {
	case "config_option_update":
		s.emit(proto.KindConfigUpdated, proto.ConfigPayload{Options: u.ConfigOptions}, true)
	case "usage_update":
		// Frequent during a turn: stream it, store it when the turn ends.
		p := proto.UsagePayload{Used: u.Used, Size: u.Size, Cost: u.Cost}
		s.mu.Lock()
		s.usage = &p
		s.emitLocked(proto.KindUsage, p, false)
		running := s.state == StateRunning || s.state == StateWaiting
		s.mu.Unlock()
		if !running {
			s.storeUsage()
		}
	case "agent_message_chunk", "agent_thought_chunk":
		var b contentBlock
		if json.Unmarshal(u.Content, &b) != nil || b.Type != "text" {
			return
		}
		s.mu.Lock()
		if u.SessionUpdate == "agent_message_chunk" {
			if s.thoughtBuf.Len() > 0 {
				t := s.thoughtBuf.String()
				s.thoughtBuf.Reset()
				s.emitLocked(proto.KindAgentThought, proto.TextPayload{Text: t}, true)
			}
			s.msgBuf.WriteString(b.Text)
			s.emitLocked(proto.KindAgentDelta, proto.TextPayload{Text: b.Text}, false)
		} else {
			if s.msgBuf.Len() > 0 {
				t := s.msgBuf.String()
				s.msgBuf.Reset()
				s.emitLocked(proto.KindAgentMessage, proto.TextPayload{Text: t}, true)
			}
			s.thoughtBuf.WriteString(b.Text)
			s.emitLocked(proto.KindThoughtDelta, proto.TextPayload{Text: b.Text}, false)
		}
		s.mu.Unlock()
	case "tool_call", "tool_call_update":
		var t rawTool
		if json.Unmarshal(raw, &t) != nil {
			return
		}
		kind := proto.KindToolUpdate
		if u.SessionUpdate == "tool_call" {
			kind = proto.KindToolStart
		}
		s.emit(kind, t.payload(), true)
	case "plan":
		s.emit(proto.KindAgentPlan, map[string]json.RawMessage{"entries": u.Entries}, true)
	case "current_mode_update":
		s.emit(proto.KindModeChanged, map[string]string{"mode_id": u.CurrentModeID}, true)
	case "available_commands_update":
		s.emit(proto.KindCommandsUpdated, map[string]json.RawMessage{"commands": u.Commands}, true)
	}
}

func (s *Session) onPermission(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ToolCall rawTool `json:"toolCall"`
		Options  []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	pl := proto.PermissionRequestedPayload{Tool: p.ToolCall.payload()}
	for _, o := range p.Options {
		pl.Options = append(pl.Options, proto.PermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	opt := s.ask(ctx, pl).OptionID
	if opt == "" {
		return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, nil
	}
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": opt}}, nil
}

// ask asks the user and waits for the answer, which has no option if the
// request was cancelled.
func (s *Session) ask(ctx context.Context, pl proto.PermissionRequestedPayload) proto.PermissionReq {
	pl.RequestID = randomID()
	ch := make(chan proto.PermissionReq, 1)
	s.mu.Lock()
	if s.state == StateEnded {
		s.mu.Unlock()
		return proto.PermissionReq{RequestID: pl.RequestID}
	}
	s.perms[pl.RequestID] = ch
	if s.state == StateRunning {
		s.state = StateWaiting
	}
	s.emitLocked(proto.KindPermissionReq, pl, true)
	s.mu.Unlock()
	select {
	case ans, ok := <-ch:
		if ok {
			return ans
		}
	case <-ctx.Done():
		s.mu.Lock()
		s.settleLocked(proto.PermissionReq{RequestID: pl.RequestID})
		s.mu.Unlock()
	}
	return proto.PermissionReq{RequestID: pl.RequestID}
}

// tailBuffer keeps the last max bytes written.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
