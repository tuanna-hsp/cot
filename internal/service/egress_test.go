package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestEgressProfile(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	set := func(u *store.User, mode string, allow ...string) error {
		_, err := e.svc.SetEgress(ctx, u, "myapp", EgressReq{Mode: mode, Allow: allow})
		return err
	}
	if err := set(e.bob, store.EgressAllowlist); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("bob is no maintainer: %v", err)
	}
	for _, bad := range [][]string{{"https://pypi.org/simple"}, {"*"}} {
		if err := set(e.alice, store.EgressAllowlist, bad...); !errors.Is(err, ErrInvalid) {
			t.Errorf("allowlist %v: %v", bad, err)
		}
	}
	if err := set(e.alice, "closed"); !errors.Is(err, ErrInvalid) {
		t.Errorf("mode: %v", err)
	}

	// An open environment's sandboxes keep their network card and no proxy.
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if e.fr.Instances[x.DriverRef].Egress.Restricted {
		t.Fatal("open environment, restricted sandbox")
	}
	// Every sandbox uses the proxy, which holds back its secrets.
	if env := e.svc.sandboxEnv(ctx, e.alice, x); env["https_proxy"] == "" || env["NODE_EXTRA_CA_CERTS"] == "" {
		t.Fatalf("open sandbox without the proxy: %v", env)
	}

	// An allowlist reaches new sandboxes with the agents' hosts added.
	if err := set(e.alice, store.EgressAllowlist, " PyPI.org ", "*.pythonhosted.org"); err != nil {
		t.Fatal(err)
	}
	y, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "closed"})
	if err != nil {
		t.Fatal(err)
	}
	p := e.fr.Instances[y.DriverRef].Egress
	if !p.Restricted || !p.Allows("pypi.org") || !p.Allows("files.pythonhosted.org") ||
		!p.Allows("api.anthropic.com") || !p.Allows("github.com") || p.Allows("example.com") {
		t.Fatalf("policy: %+v", p)
	}
	y, _ = e.svc.GetSandbox(ctx, e.alice, "closed")
	if env := e.svc.sandboxEnv(ctx, e.alice, y); env["https_proxy"] != "http://127.0.0.1:3128" || env["NO_PROXY"] == "" {
		t.Fatalf("restricted sandbox env: %v", env)
	}

	// A stopped sandbox takes the new profile when it starts again.
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "open", false); err != nil {
		t.Fatal(err)
	}
	if e.fr.Instances[x.DriverRef].Egress.Restricted {
		t.Fatal("stopping changed the profile")
	}
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "open", true); err != nil {
		t.Fatal(err)
	}
	if got := e.fr.Instances[x.DriverRef].Egress; !got.Restricted || !slices.Equal(got.Allow, p.Allow) {
		t.Fatalf("after resume: %+v", got)
	}
	if err := set(e.alice, store.EgressOpen); err != nil {
		t.Fatal(err)
	}
	if env, _ := e.svc.GetEnvironment(ctx, e.alice, "myapp"); env.EgressMode != store.EgressOpen || len(env.EgressAllow) != 0 {
		t.Fatalf("environment: %+v", env)
	}
}

func TestEgressDeniedNotice(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	if _, err := g.svc.SetEgress(ctx, g.alice, "myapp", EgressReq{Mode: store.EgressAllowlist}); err != nil {
		t.Fatal(err)
	}
	s := waitStatus(t, g.env, g.start(StartSessionReq{}).ID, store.SessionIdle)
	x, err := g.svc.Store.GetSandboxByID(ctx, s.SandboxID)
	if err != nil {
		t.Fatal(err)
	}
	g.svc.EgressDenied(x.DriverRef, "evil.example")
	if n := g.notices(s.ID); !strings.Contains(n, "evil.example") || !strings.Contains(n, "myapp") {
		t.Fatalf("notices: %s", n)
	}
}
