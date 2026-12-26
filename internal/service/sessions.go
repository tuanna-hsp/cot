package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// KindStatus is an ephemeral hub event carrying a session's new status.
const KindStatus = "session.status"

// ErrBusy is returned when a session cannot take a prompt right now.
var ErrBusy = fmt.Errorf("%w: the agent is busy with a turn", store.ErrConflict)

func randomToken() string { return ident.Random(32) }

// ---------------------------------------------------------------------------
// Live state: hub and pumps. Created lazily so Service stays a plain struct.

type live struct {
	mu     sync.Mutex
	subs   map[string]map[chan *store.SessionEvent]struct{} // session id -> subscribers
	pumps  map[string]*pump                                 // session id -> pump
	agents map[string]*http.Client                          // sandbox driver ref -> client

	locks     map[string]*sync.Mutex        // sandbox id -> lifecycle lock
	shells    map[string]*shell             // session id -> its terminal
	attached  map[string]int                // sandbox id -> open terminals and running git actions
	envUsed   map[string]time.Time          // environment id -> last use
	setups    map[string]context.CancelFunc // session id -> cancels its setup
	previewed map[string]time.Time          // session id -> when its preview last counted as activity
	sendNext  map[string]string             // session id -> queued message to send when its turn stops
}

type pump struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *Service) state() *live {
	s.liveOnce.Do(func() {
		s.live = &live{subs: map[string]map[chan *store.SessionEvent]struct{}{}, pumps: map[string]*pump{}, agents: map[string]*http.Client{},
			locks: map[string]*sync.Mutex{}, shells: map[string]*shell{}, attached: map[string]int{}, envUsed: map[string]time.Time{}, setups: map[string]context.CancelFunc{}, sendNext: map[string]string{}, previewed: map[string]time.Time{}}
	})
	return s.live
}

// subscribe returns a channel of the session's live events (durable events
// carry their stored id; ephemeral ones have id 0).
func (s *Service) subscribe(sessionID string) (chan *store.SessionEvent, func()) {
	l := s.state()
	ch := make(chan *store.SessionEvent, 1024)
	l.mu.Lock()
	if l.subs[sessionID] == nil {
		l.subs[sessionID] = map[chan *store.SessionEvent]struct{}{}
	}
	l.subs[sessionID][ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		if _, ok := l.subs[sessionID][ch]; ok {
			delete(l.subs[sessionID], ch)
			close(ch)
		}
		if len(l.subs[sessionID]) == 0 {
			delete(l.subs, sessionID)
		}
		l.mu.Unlock()
	}
}

func (s *Service) publish(sessionID string, ev *store.SessionEvent) {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	for ch := range l.subs[sessionID] {
		select {
		case ch <- ev:
		default:
			// Slow consumer: disconnect it; it resumes from its last id.
			delete(l.subs[sessionID], ch)
			close(ch)
		}
	}
}

// record stores a cotd-originated event and publishes it.
func (s *Service) record(ctx context.Context, sessionID, kind string, payload any) {
	b, _ := json.Marshal(payload)
	ev := &store.SessionEvent{Kind: kind, Payload: b}
	if err := s.Store.AppendSessionEvent(ctx, sessionID, ev); err != nil {
		s.Log.Warn("store session event", "session", sessionID, "err", err)
		return
	}
	s.publish(sessionID, ev)
}

func (s *Service) setSessionStatus(ctx context.Context, sessionID, status string) {
	_ = s.Store.UpdateSession(ctx, sessionID, store.SessionUpdate{Status: &status})
	b, _ := json.Marshal(map[string]string{"status": status})
	s.publish(sessionID, &store.SessionEvent{TS: time.Now().UTC().Format(time.RFC3339Nano), Kind: KindStatus, Payload: b})
}

// ---------------------------------------------------------------------------
// Agent client

type agentError struct {
	Code int
	Msg  string
}

func (e *agentError) Error() string { return fmt.Sprintf("sandbox agent: %s (HTTP %d)", e.Msg, e.Code) }

func (s *Service) agentClient(ref string) *http.Client {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if c, ok := l.agents[ref]; ok {
		return c
	}
	c := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return s.Runner.DialAgent(ctx, ref)
		},
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}}
	l.agents[ref] = c
	return c
}

func (s *Service) forgetAgent(ref string) {
	l := s.state()
	l.mu.Lock()
	if c, ok := l.agents[ref]; ok {
		c.CloseIdleConnections()
		delete(l.agents, ref)
	}
	l.mu.Unlock()
}

// agentDo calls the agent of sandbox x. body and out may be nil.
func (s *Service) agentDo(ctx context.Context, x *store.Sandbox, method, path string, body, out any) error {
	token, err := s.Store.SandboxAgentToken(ctx, x.ID)
	if err != nil {
		return err
	}
	if token == "" {
		return invalid("sandbox %s predates agent sessions; clone a new one", x.Name)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.agentClient(x.DriverRef).Do(req)
	if err != nil {
		return fmt.Errorf("sandbox agent unreachable: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&e)
		return &agentError{Code: res.StatusCode, Msg: e.Error}
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Pumps: one goroutine per live session moves agent events into the store.

func (s *Service) startPump(sessionID string, x *store.Sandbox) {
	l := s.state()
	l.mu.Lock()
	if _, ok := l.pumps[sessionID]; ok {
		l.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &pump{cancel: cancel, done: make(chan struct{})}
	l.pumps[sessionID] = p
	l.mu.Unlock()
	go func() {
		defer close(p.done)
		defer func() {
			l.mu.Lock()
			if l.pumps[sessionID] == p {
				delete(l.pumps, sessionID)
			}
			l.mu.Unlock()
		}()
		s.runPump(ctx, sessionID, x)
	}()
}

// stopPump cancels a pump, optionally waiting for it to drain first.
func (s *Service) stopPump(sessionID string, drain time.Duration) {
	l := s.state()
	l.mu.Lock()
	p := l.pumps[sessionID]
	l.mu.Unlock()
	if p == nil {
		return
	}
	if drain > 0 {
		select {
		case <-p.done:
			return
		case <-time.After(drain):
		}
	}
	p.cancel()
	<-p.done
}

func (s *Service) runPump(ctx context.Context, sessionID string, x *store.Sandbox) {
	backoff := 250 * time.Millisecond
	for ctx.Err() == nil {
		sess, err := s.Store.GetSession(ctx, sessionID)
		if err != nil {
			return // deleted
		}
		if sess.Status == store.SessionEnded {
			return
		}
		ended, err := s.pumpOnce(ctx, sess, x)
		if ended || ctx.Err() != nil {
			return
		}
		var ae *agentError
		if errors.As(err, &ae) && ae.Code == http.StatusNotFound {
			s.record(ctx, sessionID, proto.KindSystemNotice, proto.TextPayload{Text: "the sandbox agent no longer has this session", Level: "warn"})
			s.setSessionStatus(ctx, sessionID, store.SessionEnded)
			return
		}
		if cur, err := s.Store.GetSandboxByID(ctx, x.ID); err != nil || cur.Status != store.SandboxRunning {
			return // endSessions handles stopped sandboxes
		}
		if err != nil {
			s.Log.Debug("session stream", "session", sessionID, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Second)
	}
}

// pumpOnce follows the agent's event stream until it ends. It reports whether
// the session ended.
func (s *Service) pumpOnce(ctx context.Context, sess *store.Session, x *store.Sandbox) (bool, error) {
	token, err := s.Store.SandboxAgentToken(ctx, x.ID)
	if err != nil {
		return false, err
	}
	url := "http://agent/v1/sessions/" + sess.AgentRef + "/events?after=" + strconv.FormatInt(sess.AgentAckedSeq, 10)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := s.agentClient(x.DriverRef).Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, &agentError{Code: res.StatusCode, Msg: "events"}
	}

	acks := make(chan int64, 1)
	ackDone := make(chan struct{})
	go func() {
		defer close(ackDone)
		for seq := range acks {
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = s.agentDo(actx, x, "POST", "/v1/sessions/"+sess.AgentRef+"/ack", proto.AckReq{Seq: seq}, nil)
			cancel()
		}
	}()
	defer func() {
		close(acks)
		<-ackDone
	}()
	ack := func(seq int64) {
		select {
		case <-acks: // replace a pending ack with the newer one
		default:
		}
		acks <- seq
	}

	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	last := sess.AgentAckedSeq
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev proto.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.Seq == 0 {
			s.publish(sess.ID, &store.SessionEvent{TS: ev.TS, Kind: ev.Kind, Payload: ev.Payload})
			continue
		}
		if ev.Seq <= last {
			continue
		}
		se := &store.SessionEvent{AgentRef: sess.AgentRef, AgentSeq: ev.Seq, TS: ev.TS, Kind: ev.Kind, Payload: ev.Payload}
		if err := s.Store.AppendSessionEvent(context.WithoutCancel(ctx), sess.ID, se); err != nil {
			return false, err
		}
		last = ev.Seq
		if se.ID != 0 {
			s.publish(sess.ID, se)
			s.applyEvent(context.WithoutCancel(ctx), sess.ID, ev)
		}
		ack(ev.Seq)
		if ev.Kind == proto.KindSessionEnded {
			return true, nil
		}
	}
	return false, sc.Err()
}

// applyEvent updates session state from an agent event.
func (s *Service) applyEvent(ctx context.Context, sessionID string, ev proto.Event) {
	status := ""
	switch ev.Kind {
	case proto.KindSessionStarted:
		var p proto.SessionStartedPayload
		_ = json.Unmarshal(ev.Payload, &p)
		u := store.SessionUpdate{ProviderSessionID: &p.ProviderSessionID}
		if len(p.Modes) > 0 && string(p.Modes) != "null" {
			u.Modes = p.Modes
			var m struct {
				CurrentModeID string `json:"currentModeId"`
			}
			if json.Unmarshal(p.Modes, &m) == nil && m.CurrentModeID != "" {
				u.ModeID = &m.CurrentModeID
			}
		}
		if len(p.Config) > 0 && string(p.Config) != "null" {
			u.Config = p.Config
		}
		_ = s.Store.UpdateSession(ctx, sessionID, u)
		if !p.Resumed {
			_ = s.Store.BriefFromStart(ctx, sessionID)
		}
		s.rememberOptions(ctx, sessionID, p.DefaultModeID)
		status = store.SessionIdle
	case proto.KindConfigUpdated:
		var p proto.ConfigPayload
		if json.Unmarshal(ev.Payload, &p) == nil && len(p.Options) > 0 && string(p.Options) != "null" {
			_ = s.Store.UpdateSession(ctx, sessionID, store.SessionUpdate{Config: p.Options})
			s.rememberOptions(ctx, sessionID, "")
		}
	case proto.KindUsage:
		_ = s.Store.UpdateSession(ctx, sessionID, store.SessionUpdate{Usage: ev.Payload})
	case proto.KindQuota:
		// The limits are the account's, so they outlive the session.
		var p proto.QuotaPayload
		if json.Unmarshal(ev.Payload, &p) == nil && json.Valid(p.Pools) {
			if e, err := s.Store.GetSession(ctx, sessionID); err == nil {
				_ = s.Store.SetAgentQuota(ctx, e.OwnerUserID, e.HarnessID, p.Pools)
			}
		}
	case proto.KindModeChanged:
		var p struct {
			ModeID string `json:"mode_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.ModeID != "" {
			_ = s.Store.UpdateSession(ctx, sessionID, store.SessionUpdate{ModeID: &p.ModeID})
		}
	case proto.KindTurnStarted:
		s.setStep(ctx, sessionID, "")
		status = store.SessionRunning
	case proto.KindPermissionRes:
		status = store.SessionRunning
	case proto.KindToolStart, proto.KindToolUpdate:
		var p proto.ToolPayload
		if json.Unmarshal(ev.Payload, &p) == nil && p.Title != "" {
			s.setStep(ctx, sessionID, p.Title)
		}
	case proto.KindPermissionReq:
		var p proto.PermissionRequestedPayload
		if json.Unmarshal(ev.Payload, &p) == nil {
			s.setStep(ctx, sessionID, p.Tool.Title)
		}
		status = store.SessionWaiting
	case proto.KindTurnCompleted, proto.KindTurnFailed:
		status = store.SessionIdle
		go s.refreshTotals(sessionID)
		var p proto.TurnPayload
		_ = json.Unmarshal(ev.Payload, &p)
		s.setStep(ctx, sessionID, "")
		if p.StopReason != "cancelled" {
			s.credentialUsed(ctx, sessionID, ev.Kind == proto.KindTurnFailed, p.Error)
		}
		var failure *proto.TurnPayload
		if ev.Kind == proto.KindTurnFailed {
			failure = &p
		}
		defer func() { go s.turnEnded(sessionID, p.StopReason == "cancelled", failure) }()
	case proto.KindSessionEnded:
		status = store.SessionEnded
	}
	if status != "" {
		s.setSessionStatus(ctx, sessionID, status)
	}
}

// setStep keeps one line about what the agent is doing.
func (s *Service) setStep(ctx context.Context, sessionID, step string) {
	step = strings.Join(strings.Fields(step), " ")
	if r := []rune(step); len(r) > 200 {
		step = string(r[:200])
	}
	_ = s.Store.UpdateSession(ctx, sessionID, store.SessionUpdate{Step: &step})
}

// rememberOptions keeps what the harness offers, to choose from in the next
// new session. The current mode in it is the harness's default, not the one
// chosen for this session; defaultMode "" keeps the known one.
func (s *Service) rememberOptions(ctx context.Context, sessionID, defaultMode string) {
	e, err := s.Store.GetSession(ctx, sessionID)
	if err != nil || len(e.Config)+len(e.Modes) == 0 {
		return
	}
	modes := e.Modes
	if defaultMode == "" {
		if known, err := s.Store.ListHarnessOptions(ctx, e.OwnerUserID); err == nil && len(known[e.HarnessID].Modes) > 0 {
			modes = known[e.HarnessID].Modes
		}
	} else {
		var m map[string]any
		if json.Unmarshal(modes, &m) == nil && m != nil {
			m["currentModeId"] = defaultMode
			modes, _ = json.Marshal(m)
		}
	}
	_ = s.Store.SetHarnessOptions(ctx, e.OwnerUserID, e.HarnessID, store.HarnessOptions{Config: e.Config, Modes: modes})
}

// HarnessOptions returns the models, modes etc. each harness offered the actor
// in their last session.
func (s *Service) HarnessOptions(ctx context.Context, actor *store.User) (map[string]store.HarnessOptions, error) {
	if err := authz.Can(actor, authz.SelfRead, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListHarnessOptions(ctx, actor.ID)
}

// endSessions stops a sandbox's live sessions before it stops or goes away:
// harnesses get a chance to exit and their final events are drained.
func (s *Service) endSessions(ctx context.Context, x *store.Sandbox, reason string) {
	sessions, err := s.Store.ListSessions(ctx, x.ID)
	if err != nil {
		return
	}
	var live []*store.Session
	for _, e := range sessions {
		s.closeShells(e.ID)
		if e.Status != store.SessionEnded {
			live = append(live, e)
		}
	}
	if len(live) == 0 {
		s.forgetAgent(x.DriverRef)
		return
	}
	if x.Status == store.SandboxRunning {
		var wg sync.WaitGroup
		for _, e := range live {
			wg.Add(1)
			go func(e *store.Session) {
				defer wg.Done()
				sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				_ = s.agentDo(sctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/stop", nil, nil)
				s.stopPump(e.ID, 4*time.Second)
			}(e)
		}
		wg.Wait()
	}
	for _, e := range live {
		s.stopPump(e.ID, 0)
	}
	ids, _ := s.Store.EndSessionsOfSandbox(ctx, x.ID)
	for _, id := range ids {
		s.record(ctx, id, proto.KindSystemNotice, proto.TextPayload{Text: reason, Level: "info"})
		s.setSessionStatus(ctx, id, store.SessionEnded)
	}
	s.forgetAgent(x.DriverRef)
}

// resumePumps restarts pumps for a running sandbox's live sessions (after a
// cotd restart).
func (s *Service) resumePumps(ctx context.Context, x *store.Sandbox) {
	sessions, err := s.Store.ListSessions(ctx, x.ID)
	if err != nil {
		return
	}
	for _, e := range sessions {
		switch {
		case e.Status == store.SessionEnded:
		case e.AgentRef == "":
			s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: "Setting up this session was interrupted. Send a message to try again.", Level: "warn"})
			s.setSessionStatus(ctx, e.ID, store.SessionEnded)
		default:
			s.startPump(e.ID, x)
		}
	}
}

// Shutdown stops all pumps (cotd exit). Sessions keep running in their
// sandboxes and are picked up again by Reconcile.
func (s *Service) Shutdown() {
	l := s.state()
	l.mu.Lock()
	ps := make([]*pump, 0, len(l.pumps))
	for _, p := range l.pumps {
		ps = append(ps, p)
	}
	ids := slices.Collect(maps.Keys(l.shells))
	l.mu.Unlock()
	s.closeShells(ids...)
	for _, p := range ps {
		p.cancel()
		<-p.done
	}
}

// ---------------------------------------------------------------------------
// Use cases

// CreateSessionReq starts a conversation.
type CreateSessionReq struct {
	Harness string `json:"harness"`
	Title   string `json:"title,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// ListSessions lists the sessions in one of the actor's sandboxes.
func (s *Service) ListSessions(ctx context.Context, actor *store.User, sandbox string) ([]*store.Session, error) {
	x, err := s.ownSandbox(ctx, actor, sandbox)
	if err != nil {
		return nil, err
	}
	out, err := s.Store.ListSessions(ctx, x.ID)
	if out == nil {
		out = []*store.Session{}
	}
	return out, err
}

// CreateSession starts a harness session in a running sandbox.
func (s *Service) CreateSession(ctx context.Context, actor *store.User, sandbox string, req CreateSessionReq) (*store.Session, error) {
	x, err := s.runningSandbox(ctx, actor, sandbox)
	if err != nil {
		return nil, err
	}
	if x.Managed {
		return nil, invalid("sandbox %s belongs to one session; start a new session instead", x.Name)
	}
	h, err := s.agentHarness(req.Harness)
	if err != nil {
		return nil, err
	}
	return s.createSession(ctx, actor, x, h, req)
}

func (s *Service) agentHarness(id string) (harness.Harness, error) {
	h, err := s.Harnesses.Get(id)
	if err != nil {
		return h, invalid("%v", err)
	}
	if !h.Agent() {
		return h, invalid("%s has no agent adapter; it only provides credentials", h.ID)
	}
	return h, nil
}

func (s *Service) createSession(ctx context.Context, actor *store.User, x *store.Sandbox, h harness.Harness, req CreateSessionReq) (*store.Session, error) {
	if req.Cwd == "" {
		req.Cwd = "/home/dev"
	}
	if !strings.HasPrefix(req.Cwd, "/") {
		return nil, invalid("cwd must be an absolute path")
	}
	if len(req.Title) > 200 {
		req.Title = req.Title[:200]
	}
	e := &store.Session{ID: "s" + ident.Random(8), SandboxID: x.ID, OwnerUserID: actor.ID, HarnessID: h.ID,
		Title: req.Title, Cwd: req.Cwd, Status: store.SessionStarting}
	e.AgentRef = e.ID + "-" + ident.Random(2)
	if err := s.Store.CreateSession(ctx, e); err != nil {
		return nil, err
	}
	if err := s.startAgentSession(ctx, actor, x, e, nil); err != nil {
		_ = s.Store.DeleteSession(context.WithoutCancel(ctx), e.ID)
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "session.create", "session", e.ID, map[string]any{"sandbox": x.Name, "harness": h.ID})
	return s.Store.GetSession(ctx, e.ID)
}

func (s *Service) startAgentSession(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session, dirs []string) error {
	h, err := s.Harnesses.Get(e.HarnessID)
	if err != nil {
		return err
	}
	req := proto.StartSessionReq{ID: e.AgentRef, Harness: h.ID, Command: h.ACPCommand, Env: s.sandboxEnv(ctx, owner, x),
		Cwd: e.Cwd, UID: 1000, ProviderSessionID: e.ProviderSessionID,
		AdditionalDirs: dirs, ModeID: e.ModeID, Config: e.Picks, MCPServers: s.sessionMCP(ctx, owner.ID),
		Environment: s.environmentInfo(ctx, owner, x)}
	if h.KeyEnv != "" && req.Env[h.KeyEnv] != "" {
		req.AuthMethod = h.KeyMethod
	}
	if err := s.agentDo(ctx, x, "POST", "/v1/sessions", req, nil); err != nil {
		return err
	}
	s.startPump(e.ID, x)
	return nil
}

// ownSession returns one of the actor's sessions and its sandbox. Other
// users' sessions are indistinguishable from missing ones.
func (s *Service) ownSession(ctx context.Context, actor *store.User, id string) (*store.Session, *store.Sandbox, error) {
	if actor == nil {
		return nil, nil, authz.Can(nil, authz.SandboxControl, authz.Resource{})
	}
	e, err := s.Store.GetSession(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if e.OwnerUserID != actor.ID {
		return nil, nil, store.ErrNotFound
	}
	if err := authz.Can(actor, authz.SandboxControl, authz.Resource{Owner: e.OwnerUserID}); err != nil {
		return nil, nil, err
	}
	x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
	if err != nil {
		return nil, nil, err
	}
	return e, x, nil
}

// GetSession returns one of the actor's sessions.
func (s *Service) GetSession(ctx context.Context, actor *store.User, id string) (*store.Session, error) {
	e, _, err := s.ownSession(ctx, actor, id)
	if err == nil {
		s.refreshPRs(e)
	}
	return e, err
}

// SessionStream returns stored events after `after` and a live channel. The
// live channel may repeat stored events; callers skip ids they have sent.
func (s *Service) SessionStream(ctx context.Context, actor *store.User, id string, after int64) ([]*store.SessionEvent, chan *store.SessionEvent, func(), error) {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return nil, nil, nil, err
	}
	ch, cancel := s.subscribe(id)
	backlog, err := s.Store.ListSessionEvents(ctx, id, after, 0)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	return backlog, ch, cancel, nil
}

// waitStatus waits until the session leaves "starting".
func (s *Service) waitStarted(ctx context.Context, id string, timeout time.Duration) error {
	ch, cancel := s.subscribe(id)
	defer cancel()
	deadline := time.After(timeout)
	for {
		e, err := s.Store.GetSession(ctx, id)
		if err != nil {
			return err
		}
		switch e.Status {
		case store.SessionIdle:
			return nil
		case store.SessionEnded:
			return invalid("the agent could not start; see the session log")
		case store.SessionRunning, store.SessionWaiting:
			return ErrBusy
		}
		select {
		case <-ch:
		case <-deadline:
			return fmt.Errorf("the agent did not start within %s", timeout)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) liveSession(ctx context.Context, actor *store.User, id string) (*store.Session, *store.Sandbox, error) {
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return nil, nil, err
	}
	if e.Status == store.SessionEnded {
		return nil, nil, invalid("the session has ended; send a message to restart it")
	}
	return e, x, nil
}

// CancelTurn cancels the running turn.
func (s *Service) CancelTurn(ctx context.Context, actor *store.User, id string) error {
	e, x, err := s.liveSession(ctx, actor, id)
	if err != nil {
		return err
	}
	l := s.state()
	l.mu.Lock()
	delete(l.sendNext, id) // stop means stop
	l.mu.Unlock()
	return s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/cancel", nil, nil)
}

// ResolvePermission answers a pending tool permission request.
func (s *Service) ResolvePermission(ctx context.Context, actor *store.User, id string, req proto.PermissionReq) error {
	e, x, err := s.liveSession(ctx, actor, id)
	if err != nil {
		return err
	}
	req.Message, req.Environment = "", nil // cotd's to say
	change, err := s.environmentChange(ctx, e.ID, req.RequestID)
	if err != nil {
		return err
	}
	var applyErr error
	if change != nil {
		if req.OptionID != proto.OptionApply && req.OptionID != proto.OptionReject {
			return invalid("answer a change to the environment with %s or %s", proto.OptionApply, proto.OptionReject)
		}
		if req, applyErr = s.answerEnvironmentChange(ctx, actor, e, x, change, req); applyErr != nil && req.OptionID == proto.OptionApply {
			return applyErr
		}
	}
	err = s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/permission", req, nil)
	if applyErr != nil {
		return applyErr
	}
	var ae *agentError
	if errors.As(err, &ae) && ae.Code == http.StatusBadRequest {
		return invalid("%s", ae.Msg)
	}
	return err
}

// SetMode switches the harness mode (e.g. ask vs. autonomous). For a paused
// session it applies when the agent restarts.
func (s *Service) SetMode(ctx context.Context, actor *store.User, id, mode string) error {
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return err
	}
	if e.Status == store.SessionEnded {
		return s.Store.UpdateSession(ctx, id, store.SessionUpdate{ModeID: &mode})
	}
	return choiceErr(s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/mode", proto.ModeReq{ModeID: mode}, nil))
}

func choiceErr(err error) error {
	var ae *agentError
	if errors.As(err, &ae) && ae.Code < 500 {
		return invalid("%s", ae.Msg)
	}
	return err
}

// SetConfig changes a harness option such as the model or effort. The choice
// is kept when the agent restarts.
func (s *Service) SetConfig(ctx context.Context, actor *store.User, id string, req proto.ConfigReq) error {
	if req.ID == "" || len(req.ID)+len(req.Value) > 500 {
		return invalid("invalid option")
	}
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return err
	}
	u := store.SessionUpdate{Picks: map[string]string{req.ID: req.Value}}
	for k, v := range e.Picks {
		if k != req.ID {
			u.Picks[k] = v
		}
	}
	if e.Status == store.SessionEnded {
		u.Config = patchConfig(e.Config, req.ID, req.Value)
	} else if err := choiceErr(s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/config", req, nil)); err != nil {
		return err
	}
	return s.Store.UpdateSession(ctx, id, u)
}

// patchConfig sets the current value of one option in ACP config options.
func patchConfig(config json.RawMessage, id, value string) json.RawMessage {
	var opts []map[string]any
	if json.Unmarshal(config, &opts) != nil {
		return nil
	}
	for _, o := range opts {
		if o["id"] == id {
			o["currentValue"] = value
		}
	}
	b, _ := json.Marshal(opts)
	return b
}

// StopSession stops the harness and pauses the session's own sandbox; the
// conversation can be resumed later.
func (s *Service) StopSession(ctx context.Context, actor *store.User, id string) error {
	e, x, err := s.liveSession(ctx, actor, id)
	if err != nil {
		return err
	}
	if x.Managed {
		s.cancelSetup(id)
		defer s.lockWorkspace(x.ID)()
		return s.pause(ctx, x, "Paused. Send a message to continue.")
	}
	if err := s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/stop", nil, nil); err != nil {
		var ae *agentError
		if !errors.As(err, &ae) || ae.Code != http.StatusNotFound {
			return err
		}
		s.stopPump(e.ID, 0)
		s.setSessionStatus(ctx, e.ID, store.SessionEnded)
	}
	return nil
}

// DeleteSession deletes a session, its history and its own sandbox. It fails
// with UnsavedWork if that would lose git work, unless force is set.
func (s *Service) DeleteSession(ctx context.Context, actor *store.User, id string, force bool) error {
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return err
	}
	// Once the agent is ready, cancelling would end a session that may be kept.
	if e.Status == store.SessionStarting {
		s.cancelSetup(id)
	}
	defer s.lockWorkspace(x.ID)()
	if !s.sharedSandbox(ctx, x) {
		if x, err = s.Store.GetSandboxByID(ctx, x.ID); err != nil {
			return err
		}
		if !force {
			if w := s.unsavedWork(ctx, x); w.Unsaved() {
				return UnsavedWork{Work: w}
			}
		}
		if err := s.DeleteSandbox(ctx, actor, x.Name); err != nil {
			return err
		}
		s.Audit.Record(ctx, actor.ID, "session.delete", "session", e.ID, map[string]any{"sandbox": x.Name, "forced": force})
		return nil
	}
	if e.Status != store.SessionEnded && x.Status == store.SandboxRunning {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.agentDo(sctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/stop", nil, nil)
		cancel()
	}
	s.stopPump(e.ID, 2*time.Second)
	if err := s.Store.DeleteSession(ctx, e.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "session.delete", "session", e.ID, map[string]any{"sandbox": x.Name})
	return nil
}
