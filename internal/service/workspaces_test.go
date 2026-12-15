package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

func startEcho(t *testing.T, e *env, u *store.User, prompt string) *store.Session {
	t.Helper()
	s, err := e.svc.StartSession(context.Background(), u, StartSessionReq{Environment: "myapp", Harness: "echo", Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func waitStatus(t *testing.T, e *env, id, want string) *store.Session {
	t.Helper()
	var s *store.Session
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if s, _ = e.svc.Store.GetSession(context.Background(), id); s != nil && s.Status == want {
			return s
		}
	}
	t.Fatalf("session never became %s: %+v", want, s)
	return nil
}

// workEnv is a setup where sandboxes report `work` as their git state.
func workEnv(t *testing.T) (*env, *string) {
	e := setup(t)
	e.echoHarness(t)
	e.environment(t, e.alice, "myapp")
	t.Cleanup(e.svc.Shutdown)
	work := "ok\n"
	e.fr.ExecHook = func(_ string, req runner.ExecReq) (runner.ExecResult, error) {
		if req.Command[2] == workScript {
			return runner.ExecResult{Stdout: work}, nil
		}
		if req.Command[2] == listReposScript {
			return runner.ExecResult{Stdout: "/home/dev/app\tabc\tmain\t\n"}, nil
		}
		return runner.ExecResult{}, nil
	}
	return e, &work
}

func TestSessionsAreIsolated(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	a := startEcho(t, e, e.alice, "hello there")
	b := startEcho(t, e, e.alice, "")
	if a.SandboxID == b.SandboxID {
		t.Fatal("sessions share a sandbox")
	}
	if a.Status != store.SessionStarting || len(a.Queue) != 1 || a.Queue[0].Text != "hello there" {
		t.Fatalf("new session: %+v", a)
	}
	a = waitStatus(t, e, a.ID, store.SessionWaiting)
	if len(a.Queue) != 0 || a.Cwd != "/home/dev/app" || a.Title != "hello there" || a.Environment == "" || a.WorkspaceStatus != store.SandboxRunning {
		t.Fatalf("session: %+v", a)
	}
	// The first prompt is sent by the server.
	waitEvent(t, e.svc, e.alice, a.ID, 0, proto.KindPermissionReq)

	if _, err := e.svc.CreateSession(ctx, e.alice, a.Sandbox, CreateSessionReq{Harness: "echo"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second session in a session's sandbox: %v", err)
	}
	if l, _ := e.svc.ListMySessions(ctx, e.alice); len(l) != 2 {
		t.Fatalf("alice sees %d sessions", len(l))
	}
	if l, _ := e.svc.ListMySessions(ctx, e.bob); len(l) != 0 {
		t.Fatalf("bob sees %d sessions", len(l))
	}
	for name, err := range map[string]error{
		"work":   func() error { _, err := e.svc.SessionWork(ctx, e.bob, a.ID); return err }(),
		"resume": func() error { _, err := e.svc.ResumeSession(ctx, e.bob, a.ID); return err }(),
		"shell":  func() error { _, err := e.svc.SessionShell(ctx, e.bob, a.ID, ShellReq{}); return err }(),
		"delete": e.svc.DeleteSession(ctx, e.bob, a.ID, true),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("bob: %s: %v", name, err)
		}
	}
}

func TestStartSessionFailuresLeaveNothing(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	for _, req := range []StartSessionReq{
		{Environment: "myapp", Harness: "claude"}, // not connected
		{Environment: "myapp", Harness: "gh"},
		{Environment: "nope", Harness: "echo"},
		{Environment: "myapp", Harness: "echo", Cwd: "relative"},
		{Environment: "myapp", Harness: "echo", Repos: []RepoPick{{Repo: "git@evil:x/y"}}},
		{Environment: "myapp", Harness: "echo", Repos: []RepoPick{{Repo: "https://user:pw@example.com/x"}}},
		{Environment: "myapp", Harness: "echo", Repos: []RepoPick{{Repo: "a/b", Branch: "--upload-pack=x"}}},
		{Environment: "myapp", Harness: "echo", Repos: []RepoPick{{Repo: "a/b"}, {Repo: "https://github.com/A/b.git"}}},
	} {
		if _, err := e.svc.StartSession(ctx, e.alice, req); err == nil {
			t.Errorf("%+v started", req)
		}
	}
	if xs, _ := e.svc.Store.ListSandboxes(ctx, ""); len(xs) != 0 {
		t.Fatalf("%d sandboxes left behind", len(xs))
	}
	if len(e.fr.Instances) != 0 {
		t.Fatalf("instances left behind: %v", e.fr.Instances)
	}
}

func TestIdlePauseAndResume(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	busy := startEcho(t, e, e.alice, "needs approval")
	idle := startEcho(t, e, e.alice, "")
	waitStatus(t, e, busy.ID, store.SessionWaiting)
	waitStatus(t, e, idle.ID, store.SessionIdle)

	e.svc.Defaults.IdleTimeout = time.Hour
	e.svc.PauseIdle(ctx)
	if s := waitStatus(t, e, idle.ID, store.SessionIdle); s.WorkspaceStatus != store.SandboxRunning {
		t.Fatal("paused before the timeout")
	}
	e.svc.Defaults.IdleTimeout = time.Nanosecond
	done := e.svc.trackAttach(idle.SandboxID)
	e.svc.PauseIdle(ctx)
	if s := waitStatus(t, e, idle.ID, store.SessionIdle); s.WorkspaceStatus != store.SandboxRunning {
		t.Fatal("paused with an open terminal")
	}
	done()
	e.svc.PauseIdle(ctx)
	if s := waitStatus(t, e, idle.ID, store.SessionEnded); s.WorkspaceStatus != store.SandboxStopped {
		t.Fatalf("not paused: %+v", s)
	}
	if s := waitStatus(t, e, busy.ID, store.SessionWaiting); s.WorkspaceStatus != store.SandboxRunning {
		t.Fatal("paused a session waiting for approval")
	}
	// A message resumes the sandbox and the agent.
	if err := e.svc.Prompt(ctx, e.alice, idle.ID, "back again"); err != nil {
		t.Fatal(err)
	}
	if s := waitStatus(t, e, idle.ID, store.SessionWaiting); s.WorkspaceStatus != store.SandboxRunning {
		t.Fatalf("not resumed: %+v", s)
	}
}

func TestRunningCapPausesOldestIdle(t *testing.T) {
	e, _ := workEnv(t) // cap: 2
	ctx := context.Background()
	a := startEcho(t, e, e.alice, "")
	waitStatus(t, e, a.ID, store.SessionIdle)
	b := startEcho(t, e, e.alice, "")
	waitStatus(t, e, b.ID, store.SessionIdle)
	c := startEcho(t, e, e.alice, "work")
	if s := waitStatus(t, e, a.ID, store.SessionEnded); s.WorkspaceStatus != store.SandboxStopped {
		t.Fatalf("oldest not paused: %+v", s)
	}
	waitStatus(t, e, c.ID, store.SessionWaiting)
	// Resuming a pauses b.
	if err := e.svc.Prompt(ctx, e.alice, a.ID, "work too"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, b.ID, store.SessionEnded)
	waitStatus(t, e, a.ID, store.SessionWaiting)
	// Everything is busy now.
	if _, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo"}); !errors.Is(err, store.ErrQuota) {
		t.Fatalf("over the cap: %v", err)
	}
}

func TestDeleteGuardsUnsavedWork(t *testing.T) {
	e, work := workEnv(t)
	ctx := context.Background()
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)
	var uw UnsavedWork

	*work = "/home/dev/app\tmain\t2\t1\t0\nok\n"
	if err := e.svc.DeleteSession(ctx, e.alice, s.ID, false); !errors.As(err, &uw) || uw.Work.Repos[0].Uncommitted != 2 {
		t.Fatalf("deleted unsaved work: %v", err)
	}
	// The finding is remembered while paused.
	if err := e.svc.StopSession(ctx, e.alice, s.ID); err != nil {
		t.Fatal(err)
	}
	*work = "ok\n"
	if err := e.svc.DeleteSession(ctx, e.alice, s.ID, false); !errors.As(err, &uw) || !uw.Work.Known {
		t.Fatalf("deleted unsaved work of a paused session: %v", err)
	}
	// A sandbox that stopped by itself was never checked.
	_ = e.svc.Store.SetSandboxWork(ctx, s.SandboxID, "")
	if err := e.svc.DeleteSession(ctx, e.alice, s.ID, false); !errors.As(err, &uw) || uw.Work.Known {
		t.Fatalf("deleted unchecked session: %v", err)
	}
	if err := e.svc.DeleteSession(ctx, e.alice, s.ID, true); err != nil {
		t.Fatal(err)
	}
	if xs, _ := e.svc.Store.ListSandboxes(ctx, ""); len(xs) != 0 || len(e.fr.Instances) != 1 {
		t.Fatal("sandbox survived its session")
	}

	// Nothing to lose: no force needed.
	s = startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)
	if err := e.svc.DeleteSession(ctx, e.alice, s.ID, false); err != nil {
		t.Fatal(err)
	}
}

func TestTokenChangeRestartsIdleAgents(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	set := func(tok string) {
		if _, err := e.svc.SetToken(ctx, e.alice, "claude", tok, ""); err != nil {
			t.Fatal(err)
		}
	}
	set("sk-ant-oat01-old")
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, s.ID, store.SessionIdle)
	set("sk-ant-oat01-new")
	if got, _ := e.svc.GetSession(ctx, e.alice, s.ID); got.Status != store.SessionEnded {
		t.Fatalf("agent kept the old token: %s", got.Status)
	}
	if err := e.svc.Prompt(ctx, e.alice, s.ID, "hi"); err != nil {
		t.Fatal(err)
	}
}

// TestWorkScript runs the real script against real repositories.
func TestWorkScript(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	sh := func(script string, args ...string) string {
		t.Helper()
		c := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
		c.Dir = home
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
		var stderr strings.Builder
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, stderr.String())
		}
		return string(out)
	}
	since := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	check := func(what string, want ...RepoWork) {
		t.Helper()
		w := parseWork(sh(workScript, since))
		if !w.Known || len(w.Repos) != len(want) {
			t.Fatalf("%s: %+v", what, w)
		}
		for i := range want {
			want[i].Path = filepath.Join(home, "app")
			if w.Repos[i] != want[i] {
				t.Fatalf("%s: got %+v want %+v", what, w.Repos[i], want[i])
			}
		}
	}
	check("no repositories")
	sh(`git init -q --bare -b main up; mv up up.bare; git init -q -b main app`)
	check("empty repository")
	// Old commits come from the snapshot, even without a remote.
	sh(`cd app; echo 1 >a; git add a; GIT_COMMITTER_DATE="2020-01-01T00:00:00Z" git commit -qm old`)
	check("snapshot's own commit")
	sh(`cd app; echo 2 >a; echo 3 >new`)
	check("dirty", RepoWork{Branch: "main", Uncommitted: 2})
	sh(`cd app; git add .; git commit -qm new; git checkout -qb feature; echo 4 >a; git commit -qam f`)
	check("unpushed", RepoWork{Branch: "feature", Unpushed: 2})
	sh(`cd app; git remote add origin ../up.bare; git push -q origin main feature 2>&1`)
	check("pushed")
	sh(`cd app; echo 5 >a; git stash -q`)
	check("stash", RepoWork{Branch: "feature", Stashes: 1})
	if got := strings.TrimSpace(sh(findRepos)); got != filepath.Join(home, "app") {
		t.Fatalf("repositories: %q", got)
	}
}

// Sessions created before sessions had their own sandboxes may share one.
func TestOlderSharedSandbox(t *testing.T) {
	e, work := workEnv(t)
	ctx := context.Background()
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "old"}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 2 {
		s, err := e.svc.CreateSession(ctx, e.alice, "old", CreateSessionReq{Harness: "echo"})
		if err != nil {
			t.Fatal(err)
		}
		waitStatus(t, e, s.ID, store.SessionIdle)
		ids = append(ids, s.ID)
	}
	*work = "/home/dev/app\tmain\t1\t0\t0\nok\n"
	if err := e.svc.DeleteSession(ctx, e.alice, ids[0], false); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := e.svc.GetSandbox(ctx, e.alice, "old"); err != nil {
		t.Fatalf("shared sandbox is gone: %v", err)
	}
	var uw UnsavedWork
	if err := e.svc.DeleteSession(ctx, e.alice, ids[1], false); !errors.As(err, &uw) {
		t.Fatalf("last session deleted unsaved work: %v", err)
	}
	if err := e.svc.DeleteSession(ctx, e.alice, ids[1], true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetSandbox(ctx, e.alice, "old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sandbox outlived its last session: %v", err)
	}
}
