package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

func (g *gitEnvironment) notices(id string) string {
	evs, _ := g.svc.Store.ListSessionEvents(context.Background(), id, 0, 0)
	var b strings.Builder
	for _, e := range evs {
		if e.Kind == proto.KindSystemNotice {
			b.Write(e.Payload)
		}
	}
	return b.String()
}

func TestStartupScript(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	shm := t.TempDir() // /dev/shm and /tmp of the sandbox
	run := g.fr.ExecHook
	g.fr.ExecHook = func(ref string, req runner.ExecReq) (runner.ExecResult, error) {
		cmd := append([]string{}, req.Command...)
		for i := range cmd {
			cmd[i] = strings.NewReplacer(startupDir, shm+"/startup", startupLog, shm+"/log").Replace(cmd[i])
		}
		req.Command = cmd
		return run(ref, req)
	}
	set := func(u *store.User, script string, timeout int) error {
		req := EnvironmentReq{StartupScript: &script}
		if timeout != 0 {
			req.StartupTimeout = &timeout
		}
		_, err := g.svc.UpdateEnvironment(ctx, u, "myapp", req)
		return err
	}
	if err := set(g.bob, "true", 0); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("bob is no maintainer: %v", err)
	}
	if err := set(g.alice, "true", 999999); !errors.Is(err, ErrInvalid) {
		t.Fatalf("time limit: %v", err)
	}
	// It runs in the repository with the owner's credentials, and what it
	// leaves in the background does not hold up the session.
	if err := set(g.alice, "echo \"$(pwd) $COT_FIRST_START ${#GH_TOKEN}\" >>~/ran\r\nsleep 20 &", 0); err != nil {
		t.Fatal(err)
	}
	s := waitStatus(t, g.env, g.start(StartSessionReq{Repos: []RepoPick{{Repo: "acme/app"}}}).ID, store.SessionIdle)
	if got := g.sh("cat ran"); !strings.HasSuffix(got, "/app 1 43") {
		t.Fatalf("ran: %q", got)
	}
	// Restarting only the agent does not run it again; a new boot does.
	g.svc.reloadAgents(ctx, g.alice, "echo")
	restart := func() {
		t.Helper()
		if err := g.svc.Prompt(ctx, g.alice, s.ID, "hi"); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, g.env, s.ID, store.SessionWaiting)
	}
	restart()
	if got := g.sh("wc -l <ran"); got != "1" {
		t.Fatalf("ran %s times", got)
	}

	// A failing script warns with its output and does not stop the session.
	if err := set(g.alice, "echo no database >&2; exit 3", 0); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(shm + "/startup")
	s = waitStatus(t, g.env, g.start(StartSessionReq{}).ID, store.SessionIdle)
	if n := g.notices(s.ID); !strings.Contains(n, "exit code 3") || !strings.Contains(n, "no database") {
		t.Fatalf("notices: %s", n)
	}
	if err := set(g.alice, "sleep 30", 1); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(shm + "/startup")
	s = waitStatus(t, g.env, g.start(StartSessionReq{}).ID, store.SessionIdle)
	if n := g.notices(s.ID); !strings.Contains(n, "did not finish within 1s") {
		t.Fatalf("notices: %s", n)
	}
}

// A new GitHub token reaches running sessions: their idle agents restart, and
// with them what the egress proxy sends to GitHub.
func TestGitHubTokenReachesSessions(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	s := waitStatus(t, g.env, g.start(StartSessionReq{Repos: []RepoPick{{Repo: "acme/app"}}}).ID, store.SessionIdle)
	x, err := g.svc.Store.GetSandboxByID(ctx, s.SandboxID)
	if err != nil {
		t.Fatal(err)
	}
	secrets := func() int { return len(g.fr.Instances[x.DriverRef].Secrets) }
	if secrets() == 0 {
		t.Fatal("the proxy has no token")
	}
	g.fr.Instances[x.DriverRef].Secrets = nil
	if _, err := g.svc.SetToken(ctx, g.alice, "gh", "github_pat_secret", ""); err != nil {
		t.Fatal(err)
	}
	if err := g.svc.Prompt(ctx, g.alice, s.ID, "push"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, g.env, s.ID, store.SessionWaiting)
	if secrets() == 0 {
		t.Fatal("the agent kept its old token")
	}
}
