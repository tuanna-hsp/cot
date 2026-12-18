package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Session-first use cases. Users start sessions; each gets a private sandbox
// ("workspace") that is created, paused, resumed and deleted with it.

// ---------------------------------------------------------------------------
// Locks and terminals

// lockWorkspace serializes lifecycle changes of one sandbox.
func (s *Service) lockWorkspace(id string) func() {
	m := s.workspaceMutex(id)
	m.Lock()
	return m.Unlock
}

func (s *Service) workspaceMutex(id string) *sync.Mutex {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks[id] == nil {
		l.locks[id] = &sync.Mutex{}
	}
	return l.locks[id]
}

// trackAttach marks a terminal as open, which keeps its sandbox from being
// paused. Call the result when the terminal closes.
func (s *Service) trackAttach(sandboxID string) func() {
	l := s.state()
	l.mu.Lock()
	l.attached[sandboxID]++
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		if l.attached[sandboxID]--; l.attached[sandboxID] <= 0 {
			delete(l.attached, sandboxID)
		}
		l.mu.Unlock()
	}
}

func (s *Service) hasTerminal(sandboxID string) bool {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.attached[sandboxID] > 0
}

// ---------------------------------------------------------------------------
// Start

// StartSessionReq starts a session in its own new sandbox.
type StartSessionReq struct {
	Environment string `json:"environment"` // default: DefaultEnvironment
	Harness     string `json:"harness"`
	Title       string `json:"title,omitempty"`
	// Repos are the repositories to work on. The first one is the working
	// directory unless Cwd is set.
	Repos []RepoPick `json:"repos,omitempty"`
	// ModeID and Config (option id -> value) choose the permission mode,
	// model and effort.
	ModeID string            `json:"mode_id,omitempty"`
	Config map[string]string `json:"config,omitempty"`
	// Cwd defaults to the first picked repository, else the environment's
	// only one, else the home directory.
	Cwd string `json:"cwd,omitempty"`
	// Prompt, if set, is sent as soon as the agent is ready.
	Prompt string        `json:"prompt,omitempty"`
	Images []proto.Image `json:"images,omitempty"`
}

// StartSession records a session and its sandbox, and sets them up in the
// background: build, clone, repositories, startup script, agent.
func (s *Service) StartSession(ctx context.Context, actor *store.User, req StartSessionReq) (*store.Session, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	h, err := s.agentHarness(req.Harness)
	if err != nil {
		return nil, err
	}
	if err := s.checkConnected(ctx, actor, h); err != nil {
		return nil, err
	}
	// An agent whose limit is used up hands the new session over at once.
	var fellBack *proto.AgentSwitchedPayload
	if label, out := s.usedUp(ctx, actor.ID, h.ID); out {
		if f, ok := s.fallbackAgent(ctx, actor.ID, h.ID); ok {
			fellBack = &proto.AgentSwitchedPayload{From: h.ID, To: f.ID, Reason: "limit", Limit: label}
			h, req.ModeID, req.Config = f.Harness, "", f.config // the choices were for the other agent
		}
	}
	if req.Prompt, err = checkMessage(req.Prompt, req.Images); err != nil {
		return nil, err
	}
	if req.Title == "" {
		req.Title = titleFrom(req.Prompt)
	}
	if len(req.Title) > 200 {
		req.Title = req.Title[:200]
	}
	if req.Cwd != "" && !strings.HasPrefix(req.Cwd, "/") {
		return nil, invalid("cwd must be an absolute path")
	}
	if len(req.Config) > 20 {
		return nil, invalid("too many options")
	}
	repos, err := sessionRepos(req.Repos)
	if err != nil {
		return nil, err
	}
	var x *store.Sandbox
	for try := 0; ; try++ {
		if err := s.freeSlot(ctx, actor, ""); err != nil {
			return nil, err
		}
		x, err = s.newSandbox(ctx, actor, CloneReq{Environment: req.Environment, Agent: h.ID, managed: true})
		// Another start may have taken the slot.
		if errors.Is(err, store.ErrQuota) && try < 3 {
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	e := &store.Session{ID: "s" + ident.Random(8), SandboxID: x.ID, OwnerUserID: actor.ID, HarnessID: h.ID,
		Title: req.Title, Cwd: req.Cwd, Status: store.SessionStarting, ModeID: req.ModeID, Picks: req.Config}
	e.Branch = branchName(req.Title, ident.Random(2))
	err = s.Store.CreateSession(ctx, e)
	for i := 0; err == nil && i < len(repos); i++ {
		err = s.Store.PutSessionRepo(ctx, e.ID, repos[i])
	}
	if err == nil && (req.Prompt != "" || len(req.Images) > 0) {
		var m store.QueuedMessage
		if m, err = s.newMessage(ctx, e.ID, req.Prompt, req.Images); err == nil {
			err = s.Store.Enqueue(ctx, e.ID, m)
		}
	}
	if err != nil {
		bg := context.WithoutCancel(ctx)
		_ = s.Store.DeleteSession(bg, e.ID)
		s.discardSandbox(bg, x)
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "session.create", "session", e.ID, map[string]any{"sandbox": x.Name, "harness": h.ID, "repos": len(repos)})
	if fellBack != nil {
		s.record(ctx, e.ID, proto.KindAgentSwitched, fellBack)
	}

	// Building and cloning can take minutes: the client follows them as
	// session events.
	go s.begin(context.WithoutCancel(ctx), actor, x, e.ID)
	return s.Store.GetSession(ctx, e.ID)
}

// begin sets up a new session, starts its agent and sends the first message.
func (s *Service) begin(ctx context.Context, owner *store.User, x *store.Sandbox, id string) {
	defer s.lockWorkspace(x.ID)()
	e, err := s.Store.GetSession(ctx, id)
	if err != nil || e.Status != store.SessionStarting {
		return // deleted or stopped meanwhile
	}
	if err := s.launch(ctx, owner, x, e); err != nil {
		s.record(ctx, id, proto.KindSystemNotice, proto.TextPayload{Text: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "), Level: "error"})
		s.markUnread(ctx, id)
		return
	}
	m, err := s.Store.TakeQueued(ctx, id, "")
	if err != nil {
		return // started without a message
	}
	s.publishQueue(id)
	if err := s.deliver(ctx, x, e, m); err != nil {
		s.Log.Warn("send first message", "session", id, "err", err)
	}
}

// launch prepares a session's repositories and (re)starts its agent, resuming
// the conversation if there is one. It returns when the agent is ready; if it
// fails, the session is ended and can be launched again. The caller holds the
// workspace lock.
func (s *Service) launch(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) error {
	lctx, cancel := context.WithCancel(ctx)
	l := s.state()
	l.mu.Lock()
	l.setups[e.ID] = cancel
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.setups, e.ID)
		l.mu.Unlock()
		cancel()
	}()
	err := s.launchAgent(lctx, owner, x, e)
	if err == nil {
		go s.refreshTotals(e.ID) // the branch, for the UI
		return nil
	}
	s.setSessionStatus(ctx, e.ID, store.SessionEnded)
	var ge *gitError
	switch {
	case lctx.Err() != nil:
		return invalid("Stopped before the session was ready. Send a message to try again.")
	case errors.As(err, &ge):
		return invalid("%v", err)
	}
	return err
}

func (s *Service) launchAgent(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) error {
	s.ensureGitIdentity(ctx, owner)
	var dirs []string
	if x.Status == store.SandboxProvisioning {
		say := func(m string) { s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: m, Level: "info"}) }
		lctx := withLive(ctx, func(m string) { s.publishSetupOutput(e.ID, m) })
		if err := s.provision(lctx, owner, x, e.HarnessID, say); err != nil {
			return err
		}
	}
	if h, err := s.Harnesses.Get(e.HarnessID); err == nil {
		say := func(m string) { s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: m, Level: "info"}) }
		if err := s.ensureAgent(ctx, x, h, say); err != nil {
			return err
		}
	}
	if x.Managed {
		var err error
		if e.Cwd, dirs, err = s.setupRepos(ctx, owner, x, e); err != nil {
			return err
		}
		if _, bad := s.secretEnv(ctx, owner.ID, x.EnvironmentID); len(bad) > 0 {
			s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Level: "warn",
				Text: "Some secrets could not be read and are not set: " + strings.Join(bad, ", ") + ". Save them again in Settings → Secrets, or ask an admin to."})
		}
		s.installSkills(ctx, owner, x, e)
		if err := s.runStartup(ctx, owner, x, e); err != nil {
			return err
		}
	}
	e.AgentRef = e.ID + "-" + ident.Random(2)
	if err := s.Store.UpdateSession(ctx, e.ID, store.SessionUpdate{AgentRef: &e.AgentRef, Cwd: &e.Cwd}); err != nil {
		return err
	}
	if err := s.startAgentSession(ctx, owner, x, e, dirs); err != nil {
		return err
	}
	return s.waitStarted(ctx, e.ID, 90*time.Second)
}

// cancelSetup interrupts a session that is being set up, so that stopping or
// deleting it does not wait for a long clone.
func (s *Service) cancelSetup(sessionID string) {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if cancel := l.setups[sessionID]; cancel != nil {
		cancel()
	}
}

// checkConnected refuses a harness whose token the user has not saved yet.
// Directory logins (Codex) are made in the session's terminal instead.
func (s *Service) checkConnected(ctx context.Context, actor *store.User, h harness.Harness) error {
	if h.Strategy != harness.EnvToken || h.Optional {
		return nil
	}
	conns, err := s.Store.ListAuthConnections(ctx, actor.ID)
	if err != nil {
		return err
	}
	for _, c := range conns {
		if c.HarnessID == h.ID {
			return nil
		}
	}
	return invalid("%s is not connected; add your token in Settings → Credentials first", h.DisplayName)
}

// discardSandbox removes a managed sandbox that has no session.
func (s *Service) discardSandbox(ctx context.Context, x *store.Sandbox) {
	if err := s.Runner.Delete(ctx, x.DriverRef); err != nil && !errors.Is(err, runner.ErrNotFound) {
		s.Log.Warn("discard sandbox", "sandbox", x.Name, "err", err)
		_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxError, "could not be removed: "+err.Error())
		return
	}
	s.forgetAgent(x.DriverRef)
	_ = s.Store.DeleteSandbox(ctx, x.ID)
}

// ListMySessions lists all of the actor's sessions, newest first.
func (s *Service) ListMySessions(ctx context.Context, actor *store.User) ([]*store.Session, error) {
	if err := authz.Can(actor, authz.SelfRead, authz.Resource{}); err != nil {
		return nil, err
	}
	out, err := s.Store.ListSessionsOfOwner(ctx, actor.ID)
	if out == nil {
		out = []*store.Session{}
	}
	return out, err
}

// ---------------------------------------------------------------------------
// Pause and resume

// ensureRunning starts a session's sandbox if it is stopped. The caller holds
// the workspace lock.
func (s *Service) ensureRunning(ctx context.Context, owner *store.User, x *store.Sandbox) error {
	cur, err := s.Store.GetSandboxByID(ctx, x.ID)
	if err != nil {
		return err
	}
	*x = *cur
	switch x.Status {
	case store.SandboxRunning:
		return nil
	case store.SandboxStopped:
	default:
		return invalid("this session's sandbox is not usable (%s) %s", x.Status, x.Error)
	}
	if err := s.freeSlot(ctx, owner, x.ID); err != nil {
		return err
	}
	_ = s.Store.SetSandboxWork(ctx, x.ID, "")
	if err := s.applyEgress(ctx, x); err != nil {
		return err
	}
	if err := s.Runner.StartSandbox(ctx, x.DriverRef, owner.ID, s.dirHarnesses()); err != nil {
		return fmt.Errorf("resume the session's sandbox: %w", err)
	}
	x.Status = store.SandboxRunning
	return s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxRunning, "")
}

// ResumeSession makes a session's sandbox usable (for its terminal) without
// starting the agent.
func (s *Service) ResumeSession(ctx context.Context, actor *store.User, id string) (*store.Session, error) {
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	defer s.lockWorkspace(x.ID)()
	if err := s.ensureRunning(ctx, actor, x); err != nil {
		return nil, err
	}
	// Count opening a terminal as activity.
	_ = s.Store.UpdateSession(ctx, e.ID, store.SessionUpdate{})
	return s.Store.GetSession(ctx, e.ID)
}

// pausable reports whether a sandbox's sessions are all inactive and since
// when. Sessions that work or wait for an approval are never paused.
func (s *Service) pausable(ctx context.Context, x *store.Sandbox) (bool, time.Time) {
	var last time.Time
	if x.Status != store.SandboxRunning || s.hasTerminal(x.ID) {
		return false, last
	}
	es, err := s.Store.ListSessions(ctx, x.ID)
	if err != nil || len(es) == 0 {
		return false, last
	}
	for _, e := range es {
		if e.Status != store.SessionIdle && e.Status != store.SessionEnded {
			return false, last
		}
		t, err := time.Parse(time.RFC3339Nano, e.UpdatedAt)
		if err != nil {
			return false, last
		}
		if t.After(last) {
			last = t
		}
	}
	return true, last
}

// tryPause pauses a sandbox unless it is in use or was active after idleSince.
func (s *Service) tryPause(ctx context.Context, id string, idleSince time.Time, reason string) (bool, error) {
	m := s.workspaceMutex(id)
	if !m.TryLock() {
		return false, nil
	}
	defer m.Unlock()
	x, err := s.Store.GetSandboxByID(ctx, id)
	if err != nil {
		return false, err
	}
	if ok, last := s.pausable(ctx, x); !ok || last.After(idleSince) {
		return false, nil
	}
	return true, s.pause(ctx, x, reason)
}

// pause stops a sandbox; files and conversation stay. The caller holds the
// workspace lock.
func (s *Service) pause(ctx context.Context, x *store.Sandbox, reason string) error {
	s.rememberWork(ctx, x)
	s.endSessions(ctx, x, reason)
	if err := s.Runner.StopSandbox(ctx, x.DriverRef, x.OwnerUserID, s.dirHarnesses()); err != nil {
		return err
	}
	return s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxStopped, "")
}

// freeSlot makes room under the owner's running cap by pausing their least
// recently used inactive session. exceptID is never paused.
func (s *Service) freeSlot(ctx context.Context, owner *store.User, exceptID string) error {
	limit := owner.MaxRunningSandboxes
	if limit <= 0 {
		return nil
	}
	for {
		n, err := s.Store.CountRunning(ctx, owner.ID)
		if err != nil || n < limit {
			return err
		}
		xs, err := s.Store.ListSandboxes(ctx, owner.ID)
		if err != nil {
			return err
		}
		var victim *store.Sandbox
		var oldest time.Time
		for _, x := range xs {
			if x.ID == exceptID {
				continue
			}
			if ok, last := s.pausable(ctx, x); ok && (victim == nil || last.Before(oldest)) {
				victim, oldest = x, last
			}
		}
		if victim == nil {
			return fmt.Errorf("%w: all %d of your running sessions are busy; wait for one to finish, stop it or close its terminal", store.ErrQuota, n)
		}
		paused, err := s.tryPause(ctx, victim.ID, oldest, "Paused to make room for another session. Send a message to continue.")
		if err != nil {
			return fmt.Errorf("pause an inactive session: %w", err)
		}
		if !paused { // it just became active; look again
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}

// PauseIdle pauses sessions without activity for Defaults.IdleTimeout, and stops
// environments that nobody has used for as long.
func (s *Service) PauseIdle(ctx context.Context) {
	if s.Defaults.IdleTimeout <= 0 {
		return
	}
	xs, err := s.Store.ListSandboxes(ctx, "")
	if err != nil {
		s.Log.Warn("idle check", "err", err)
		return
	}
	since := time.Now().Add(-s.Defaults.IdleTimeout)
	for _, x := range xs {
		if ok, last := s.pausable(ctx, x); !ok || last.After(since) {
			continue
		}
		paused, err := s.tryPause(ctx, x.ID, since, "Paused after inactivity. Send a message to continue.")
		if err != nil {
			s.Log.Warn("pause idle session", "sandbox", x.Name, "err", err)
		} else if paused {
			s.Log.Info("paused idle session", "sandbox", x.Name)
		}
	}
}

// ---------------------------------------------------------------------------
// Unsaved work

// RepoWork is work in a repository that exists nowhere else.
type RepoWork struct {
	Path        string `json:"path"`
	Branch      string `json:"branch,omitempty"`
	Uncommitted int    `json:"uncommitted"` // changed or untracked files
	Unpushed    int    `json:"unpushed"`    // commits made here, on no remote
	Stashes     int    `json:"stashes"`
}

// Work is what deleting a session would lose.
type Work struct {
	// Known is false when the sandbox could not be checked.
	Known bool       `json:"known"`
	Repos []RepoWork `json:"repos"` // only repositories with unsaved work
	// Shared is true for sessions from before every session had its own
	// sandbox: others still use this one, so its files are kept.
	Shared bool `json:"shared,omitempty"`
}

// Unsaved reports whether deleting may lose work.
func (w Work) Unsaved() bool { return !w.Known || len(w.Repos) > 0 }

// UnsavedWork refuses a delete that would lose work.
type UnsavedWork struct{ Work Work }

func (e UnsavedWork) Error() string {
	if !e.Work.Known {
		return "could not check this session for unsaved work"
	}
	var ps []string
	for _, r := range e.Work.Repos {
		ps = append(ps, r.Path)
	}
	return "this session has uncommitted or unpushed work in " + strings.Join(ps, ", ")
}

const findRepos = `find "$HOME" -maxdepth 5 -name node_modules -prune -o -name .git -print -prune 2>/dev/null | while IFS= read -r g; do echo "${g%/.git}"; done`

// workScript prints "ok", then one tab-separated line per repository: path,
// branch, uncommitted files, unpushed commits and stashes since $1. Commits
// and stashes older than the sandbox are in its snapshot. Any repository that
// git cannot read fails the whole check.
const workScript = `set -e
repos=$(` + findRepos + `)
[ -n "$repos" ] || { echo ok; exit 0; }
printf '%s\n' "$repos" | while IFS= read -r r; do
  cd "$r"
  dirty=$(git status --porcelain)
  if [ -n "$dirty" ]; then dirty=$(printf '%s\n' "$dirty" | wc -l); else dirty=0; fi
  head=HEAD; git rev-parse -q --verify HEAD >/dev/null || head=
  unpushed=$(git rev-list --count --since="$1" --branches $head --not --remotes)
  stashes=0
  if git rev-parse -q --verify refs/stash >/dev/null; then stashes=$(git rev-list -g --count --since="$1" refs/stash); fi
  printf '%s\t%s\t%d\t%d\t%d\n' "$r" "$(git branch --show-current)" "$dirty" "$unpushed" "$stashes"
done
echo ok`

func (s *Service) execAsDev(ctx context.Context, x *store.Sandbox, script string, args ...string) (runner.ExecResult, error) {
	return s.execAsDevWith(ctx, x, "", script, args...)
}

func (s *Service) execAsDevWith(ctx context.Context, x *store.Sandbox, stdin, script string, args ...string) (runner.ExecResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{
		Command: append([]string{"sh", "-c", script, "sh"}, args...), UID: 1000, Cwd: "/home/dev", Stdin: stdin,
		Env: map[string]string{"GIT_OPTIONAL_LOCKS": "0"}})
}

// inspectWork looks for unsaved git work in a running sandbox.
func (s *Service) inspectWork(ctx context.Context, x *store.Sandbox) Work {
	unknown := Work{Repos: []RepoWork{}}
	created, err := time.Parse(time.RFC3339Nano, x.CreatedAt)
	if err != nil {
		return unknown
	}
	res, err := s.execAsDev(ctx, x, workScript, created.UTC().Format(time.RFC3339))
	if err != nil || res.Exit != 0 {
		s.Log.Warn("check for unsaved work", "sandbox", x.Name, "exit", res.Exit, "stderr", strings.TrimSpace(res.Stderr), "err", err)
		return unknown
	}
	return parseWork(res.Stdout)
}

func parseWork(out string) Work {
	w := Work{Repos: []RepoWork{}}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[len(lines)-1] != "ok" {
		return w
	}
	for _, l := range lines[:len(lines)-1] {
		f := strings.Split(l, "\t")
		if len(f) != 5 {
			return Work{Repos: []RepoWork{}}
		}
		var n [3]int
		for i := range n {
			v, err := strconv.Atoi(f[2+i])
			if err != nil {
				return Work{Repos: []RepoWork{}}
			}
			n[i] = v
		}
		if n[0]+n[1]+n[2] > 0 {
			w.Repos = append(w.Repos, RepoWork{Path: f[0], Branch: f[1], Uncommitted: n[0], Unpushed: n[1], Stashes: n[2]})
		}
	}
	w.Known = true
	return w
}

// rememberWork stores a running sandbox's unsaved work before it stops.
func (s *Service) rememberWork(ctx context.Context, x *store.Sandbox) {
	if x.Status != store.SandboxRunning {
		return
	}
	b, _ := json.Marshal(s.inspectWork(ctx, x))
	_ = s.Store.SetSandboxWork(ctx, x.ID, string(b))
}

func (s *Service) unsavedWork(ctx context.Context, x *store.Sandbox) Work {
	if x.Status == store.SandboxRunning {
		return s.inspectWork(ctx, x)
	}
	w := Work{}
	if x.WorkJSON != "" {
		_ = json.Unmarshal([]byte(x.WorkJSON), &w)
	}
	if w.Repos == nil {
		w.Repos = []RepoWork{}
	}
	return w
}

// SessionWork reports what deleting the session would lose.
func (s *Service) SessionWork(ctx context.Context, actor *store.User, id string) (Work, error) {
	_, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return Work{}, err
	}
	if s.sharedSandbox(ctx, x) {
		return Work{Known: true, Repos: []RepoWork{}, Shared: true}, nil
	}
	return s.unsavedWork(ctx, x), nil
}

// sharedSandbox reports whether a sandbox holds several sessions.
func (s *Service) sharedSandbox(ctx context.Context, x *store.Sandbox) bool {
	es, err := s.Store.ListSessions(ctx, x.ID)
	return err != nil || len(es) > 1
}

// reloadAgents stops the owner's idle agents of a harness after its token
// changed. The next message restarts them with the new token. A token that
// is no agent's, such as GitHub's, is in every agent's environment.
func (s *Service) reloadAgents(ctx context.Context, owner *store.User, harnessID string) {
	h, err := s.Harnesses.Get(harnessID)
	all := err == nil && len(h.ACPCommand) == 0
	s.reloadAgentsIf(ctx, owner, func(e *store.Session, _ *store.Sandbox) bool { return all || e.HarnessID == harnessID })
}

// reloadAgentsIf does that for the sessions that match.
func (s *Service) reloadAgentsIf(ctx context.Context, owner *store.User, match func(*store.Session, *store.Sandbox) bool) {
	es, err := s.Store.ListSessionsOfOwner(ctx, owner.ID)
	if err != nil {
		return
	}
	for _, e := range es {
		if e.Status != store.SessionIdle || e.WorkspaceStatus != store.SandboxRunning {
			continue
		}
		x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
		if err == nil && !match(e, x) {
			continue
		}
		if err == nil {
			err = s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/stop", nil, nil)
			s.stopPump(e.ID, 4*time.Second) // wait until it has ended
		}
		if err != nil {
			s.Log.Warn("restart agent after a credential change", "session", e.ID, "err", err)
		}
	}
}
