package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
	"github.com/tuanna-hsp/cot/internal/runner/pool"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestRemoteRunner(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.svc.Pool = &pool.Pool{Local: e.fr, Locate: e.svc.LocateRef}
	e.svc.Runner = e.svc.Pool

	// The machine that will join.
	far := fake.New()
	srv := &remote.Server{R: far, Harnesses: harness.Builtin()}
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	addr := strings.TrimPrefix(hs.URL, "http://")

	if _, err := e.svc.AddRunner(ctx, e.alice, AddRunnerReq{Name: "gpu"}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("a member invited a runner: %v", err)
	}
	e.svc.Version = "v1.2.3"
	inv, err := e.svc.AddRunner(ctx, e.admin, AddRunnerReq{Name: "gpu", Users: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Version != "v1.2.3" {
		t.Fatalf("the invite names release %q, not cotd's", inv.Version)
	}
	if _, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Addr: "192.168.1.5:7790"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("joined with a LAN address: %v", err)
	}
	if _, err := e.svc.JoinRunner(ctx, JoinReq{Token: "guess", Addr: addr}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("joined with a wrong token: %v", err)
	}
	res, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Addr: addr, Info: runner.Info{Driver: "fake", OS: "linux", Arch: "arm64"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Addr: addr}); err == nil {
		t.Fatal("the token worked twice")
	}
	srv.Secret = res.Secret // what cot-runner keeps

	e.environment(t, e.alice, "train")
	// Offline until it answers.
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "train", Runner: "gpu"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("used an offline runner: %v", err)
	}
	e.svc.CheckRunners(ctx)
	if r, _ := e.svc.Store.GetRunner(ctx, "gpu"); r.Status != store.RunnerOnline || r.Arch != "amd64" {
		t.Fatalf("after the check: %+v", r)
	}

	if _, err := e.svc.CreateSandbox(ctx, e.bob, CloneReq{Environment: "train", Runner: "gpu"}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("bob used alice's runner: %v", err)
	}
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "train", Name: "w", Runner: "gpu"})
	if err != nil {
		t.Fatal(err)
	}
	if far.Instances[x.DriverRef] == nil || x.RunnerID == pool.LocalID {
		t.Fatalf("the sandbox is not on the remote runner: %+v", x)
	}
	if len(far.Created) != 1 || len(e.fr.Created) != 0 {
		t.Fatal("the build is not on the remote runner")
	}
	// The next sandbox goes where the build is, and bob's to this machine,
	// where it is built too.
	y, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "train", Name: "w2"})
	if err != nil || y.RunnerID != x.RunnerID || len(far.Created) != 1 {
		t.Fatalf("second sandbox: %+v %v", y, err)
	}
	z, err := e.svc.CreateSandbox(ctx, e.bob, CloneReq{Environment: "train", Name: "b"})
	if err != nil || z.RunnerID != pool.LocalID || len(e.fr.Created) != 1 {
		t.Fatalf("bob's sandbox: %+v %v", z, err)
	}
	if _, err := e.svc.SandboxExec(ctx, e.alice, "w", ExecReq{Command: []string{"true"}}); err != nil {
		t.Fatal(err)
	}

	// The remote runner reports a blocked host.
	e.svc.EgressDenied(x.DriverRef, "evil.example") // what its event leads to

	// The machine is gone: Cot forgets what was on it.
	hs.CloseClientConnections()
	hs.Close()
	e.svc.CheckRunners(ctx)
	if err := e.svc.RemoveRunner(ctx, e.admin, "gpu"); err != nil {
		t.Fatal(err)
	}
	if bs, _ := e.svc.Store.ListBuilds(ctx, "", ""); len(bs) != 1 || bs[0].RunnerID != pool.LocalID {
		t.Fatalf("builds after removal: %+v", bs)
	}
	if _, err := e.svc.GetSandbox(ctx, e.alice, "w"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sandbox after removal: %v", err)
	}
	if _, err := e.svc.Store.GetRunner(ctx, "gpu"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("runner after removal: %v", err)
	}
}

func TestRunnerInvites(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.svc.ListRunnerInvites(ctx, e.alice); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("a member listed invitations: %v", err)
	}
	inv, err := e.svc.AddRunner(ctx, e.admin, AddRunnerReq{Name: "gpu", Users: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.ListRunnerInvites(ctx, e.admin)
	if err != nil || len(l) != 1 || l[0].Name != "gpu" || len(l[0].Users) != 1 || l[0].CreatedBy != e.admin.ID {
		t.Fatalf("invitations: %+v %v", l, err)
	}
	if err := e.svc.CancelRunnerInvite(ctx, e.alice, "gpu"); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("a member cancelled an invitation: %v", err)
	}
	if err := e.svc.CancelRunnerInvite(ctx, e.admin, "gpu"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CancelRunnerInvite(ctx, e.admin, "gpu"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cancelled twice: %v", err)
	}
	if l, _ := e.svc.ListRunnerInvites(ctx, e.admin); len(l) != 0 {
		t.Fatalf("still listed: %+v", l)
	}
	if _, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Addr: "127.0.0.1:7790"}); err == nil {
		t.Fatal("a cancelled invitation still works")
	}
}

// A runner that connects out to cotd, as one behind NAT does.
func TestTunnelRunner(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.svc.Pool = &pool.Pool{Local: e.fr, Locate: e.svc.LocateRef}
	e.svc.Runner = e.svc.Pool
	inv, err := e.svc.AddRunner(ctx, e.admin, AddRunnerReq{Name: "home"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Info: runner.Info{Driver: "fake", OS: "linux", Arch: "arm64"}})
	if err != nil {
		t.Fatal(err)
	}
	// What the API does at remote.TunnelPath.
	cotd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := remote.ParseTunnelAuth(r.Header.Get("Authorization"))
		rn, err := e.svc.TunnelRunner(r.Context(), id, secret)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		sess, err := remote.AcceptTunnel(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		e.svc.UseTunnel(rn, sess)
	}))
	defer cotd.Close()

	for what, c := range map[string][2]string{"wrong secret": {res.ID, "guess"}, "name for ID": {"home", res.Secret}, "unknown": {"nope", res.Secret}} {
		if _, err := e.svc.TunnelRunner(ctx, c[0], c[1]); !errors.Is(err, authz.ErrDenied) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if r, _ := e.svc.Store.GetRunner(ctx, "home"); r.Status != store.RunnerOffline {
		t.Fatalf("online before connecting: %+v", r)
	}

	far := fake.New()
	srv := &remote.Server{R: far, Secret: res.Secret, Harnesses: harness.Builtin()}
	go func() { _ = remote.ServeTunnel(ctx, cotd.URL, res.ID, res.Secret, srv.Handler(), e.svc.Log) }()
	var r *store.Runner
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if r, _ = e.svc.Store.GetRunner(ctx, "home"); r.Status == store.RunnerOnline {
			break
		}
	}
	if r.Status != store.RunnerOnline {
		t.Fatalf("not online through the tunnel: %+v", r)
	}
	e.environment(t, e.alice, "home-env")
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "home-env", Runner: "home"}); err != nil {
		t.Fatal(err)
	}
	if len(far.Created) != 1 {
		t.Fatal("the build is not on the runner")
	}

	// Removed: its tunnel closes and cannot come back.
	if err := e.svc.DeleteEnvironment(ctx, e.alice, "home-env"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveRunner(ctx, e.admin, "home"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TunnelRunner(ctx, res.ID, res.Secret); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("a removed runner connected: %v", err)
	}
}

// A cotd that runs no sandboxes puts environments on runners.
func TestNoSandboxes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.svc.Pool = &pool.Pool{Local: e.fr, Locate: e.svc.LocateRef}
	e.svc.Runner = e.svc.Pool
	e.svc.NoSandboxes = true
	e.environment(t, e.alice, "web")
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "web"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("made a sandbox with no runner: %v", err)
	}
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "web", Runner: pool.LocalID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("made a sandbox here: %v", err)
	}
	far := fake.New()
	srv := &remote.Server{R: far, Harnesses: harness.Builtin()}
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	inv, _ := e.svc.AddRunner(ctx, e.admin, AddRunnerReq{Name: "home"})
	res, err := e.svc.JoinRunner(ctx, JoinReq{Token: inv.Token, Addr: strings.TrimPrefix(hs.URL, "http://")})
	if err != nil {
		t.Fatal(err)
	}
	srv.Secret = res.Secret
	defer e.svc.disconnectRunner(res.ID) // its event stream, before hs closes
	e.svc.CheckRunners(ctx)
	if rs, _ := e.svc.ListRunners(ctx, e.admin); len(rs) != 1 || rs[0].Name != "home" {
		t.Fatalf("runners: %+v", rs)
	}
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "web"})
	if err != nil || x.RunnerID != res.ID || len(far.Created) != 1 {
		t.Fatalf("%+v %v", x, err)
	}
}
