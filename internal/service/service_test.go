package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/keycheck"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/store"
)

type env struct {
	svc               *Service
	fr                *fake.Runner
	admin, alice, bob *store.User
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	fr := fake.New()
	svc := &Service{Store: st, Runner: fr, RunnerID: "local", Harnesses: harness.Builtin(),
		Audit: &audit.Log{Store: st, Log: log}, Defaults: Defaults{MaxRunning: 2}, Log: log}
	if svc.Secrets, err = seal.New(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	svc.GitHub.BaseURL = "http://127.0.0.1:1" // never the real one
	svc.Keys = keycheck.Checker{OpenAI: "http://127.0.0.1:1", Gemini: "http://127.0.0.1:1"}
	if err := svc.RegisterRunner(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "root", 0); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureDefaultEnvironment(ctx); err != nil {
		t.Fatal(err)
	}
	admin, _ := st.GetUser(ctx, "root")
	uid := func(n int) *int { return &n }
	alice, err := svc.AddUser(ctx, admin, AddUserReq{ID: "alice", UnixUID: uid(2001), GitName: "Alice", GitEmail: "alice@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := svc.AddUser(ctx, admin, AddUserReq{ID: "bob", UnixUID: uid(2002)})
	if err != nil {
		t.Fatal(err)
	}
	return &env{svc: svc, fr: fr, admin: admin, alice: alice, bob: bob}
}

func (e *env) environment(t *testing.T, owner *store.User, name string) {
	t.Helper()
	if _, err := e.svc.CreateEnvironment(context.Background(), owner, CreateEnvironmentReq{Name: name}); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyAdminsManageUsers(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	n := 3000
	if _, err := e.svc.AddUser(ctx, e.alice, AddUserReq{ID: "mallory", UnixUID: &n}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member added a user: %v", err)
	}
	if _, err := e.svc.ListAudit(ctx, e.alice, 10); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member read audit: %v", err)
	}
	if _, err := e.svc.RemoveUser(ctx, e.admin, "root"); err == nil {
		t.Fatal("removed the last admin")
	}
}

func TestEnvironmentGovernance(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	script := "apt-get install -y jq"

	// Bob is not a maintainer.
	if _, err := e.svc.UpdateEnvironment(ctx, e.bob, "myapp", EnvironmentReq{SetupScript: &script}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer changed the setup script: %v", err)
	}
	if _, err := e.svc.SetEgress(ctx, e.bob, "myapp", EgressReq{Mode: store.EgressOpen}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer changed the allowlist: %v", err)
	}
	if err := e.svc.DeleteEnvironment(ctx, e.bob, "myapp"); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer deleted: %v", err)
	}
	if _, err := e.svc.SetMaintainer(ctx, e.alice, "myapp", "bob", true); err != nil {
		t.Fatal(err)
	}
	env, err := e.svc.UpdateEnvironment(ctx, e.bob, "myapp", EnvironmentReq{SetupScript: &script})
	if err != nil || env.SetupScript != script || env.UpdatedBy != "bob" {
		t.Fatalf("maintainer update: %+v %v", env, err)
	}
	big := strings.Repeat("x", maxScript+1)
	if _, err := e.svc.UpdateEnvironment(ctx, e.bob, "myapp", EnvironmentReq{StartupScript: &big}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a script too long: %v", err)
	}
	zero := 0
	if _, err := e.svc.UpdateEnvironment(ctx, e.bob, "myapp", EnvironmentReq{SetupTimeout: &zero}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no time limit: %v", err)
	}

	// The default environment is the admins' to change, and stays.
	if err := e.svc.EnsureDefaultEnvironment(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.EnsureDefaultEnvironment(ctx); err != nil {
		t.Fatalf("twice: %v", err)
	}
	if _, err := e.svc.UpdateEnvironment(ctx, e.alice, DefaultEnvironment, EnvironmentReq{SetupScript: &script}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member changed the default environment: %v", err)
	}
	if _, err := e.svc.UpdateEnvironment(ctx, e.admin, DefaultEnvironment, EnvironmentReq{SetupScript: &script}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteEnvironment(ctx, e.admin, DefaultEnvironment); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deleted the default environment: %v", err)
	}
}

func TestOptionalCredential(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	for id, ok := range map[string]bool{"opencode": true, "antigravity": true, "codex": true, "cursor": false, "claude": false} {
		h, err := e.svc.Harnesses.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.checkConnected(ctx, e.alice, h); (err == nil) != ok {
			t.Errorf("%s without a credential: %v", id, err)
		}
	}
}

func TestSandboxesAreOwnerOnly(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	// Bob and even the admin can't see, enter, stop or delete it.
	for _, u := range []*store.User{e.bob, e.admin} {
		if _, err := e.svc.GetSandbox(ctx, u, "work"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s saw alice's sandbox: %v", u.ID, err)
		}
		if _, err := e.svc.SandboxShell(ctx, u, "work", ShellReq{}); err == nil {
			t.Errorf("%s got a shell in alice's sandbox", u.ID)
		}
		if _, err := e.svc.SandboxExec(ctx, u, "work", ExecReq{Command: []string{"id"}}); err == nil {
			t.Errorf("%s exec'd in alice's sandbox", u.ID)
		}
		if err := e.svc.DeleteSandbox(ctx, u, "work"); err == nil {
			t.Errorf("%s deleted alice's sandbox", u.ID)
		}
		if xs, _ := e.svc.ListSandboxes(ctx, u); len(xs) != 0 {
			t.Errorf("%s lists alice's sandbox", u.ID)
		}
	}
	// Bob can have a sandbox of the same name.
	if _, err := e.svc.CreateSandbox(ctx, e.bob, CloneReq{Environment: "myapp", Name: "work"}); err != nil {
		t.Fatal(err)
	}
	// Vault mounts are derived from the owner only.
	if got := e.fr.Instances[x.DriverRef].Mounts["codex"]; got != "alice" {
		t.Fatalf("alice's sandbox mounts %q's codex vault", got)
	}
	if err := e.fr.AttachCredentials(ctx, x.DriverRef, "bob", e.svc.dirHarnesses()); err == nil {
		t.Fatal("runner attached bob's vault to alice's sandbox")
	}
}

func TestCredentialsReachOnlyTheirOwner(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	if _, err := e.svc.SetToken(ctx, e.alice, "claude", "sk-ant-oat01-alice\n", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetToken(ctx, e.alice, "codex", "x", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("token for dir_mount harness: %v", err)
	}
	// The one-time code from the browser login page is not the token.
	if _, err := e.svc.SetToken(ctx, e.alice, "claude", "code#state", ""); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "code#state") {
		t.Fatalf("login code accepted or echoed: %v", err)
	}
	if _, err := e.svc.SetToken(ctx, e.alice, "claude", "a\nb", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("multi-line token: %v", err)
	}
	for _, u := range []*store.User{e.alice, e.bob} {
		if _, err := e.svc.CreateSandbox(ctx, u, CloneReq{Environment: "myapp", Name: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.SandboxExec(ctx, e.alice, "s", ExecReq{Command: []string{"env"}}); err != nil {
		t.Fatal(err)
	}
	// Her sandbox holds a placeholder; its egress proxy, the token.
	ph := e.fr.LastEnv["CLAUDE_CODE_OAUTH_TOKEN"]
	if !strings.HasPrefix(ph, "sk-ant-oat01-cotph") {
		t.Fatalf("alice's token in her sandbox = %q", ph)
	}
	x, _ := e.svc.Store.GetSandbox(ctx, e.alice.ID, "s")
	found := false
	for _, sec := range e.fr.Instances[x.DriverRef].Secrets {
		if sec.Placeholder == ph && sec.Value == "sk-ant-oat01-alice" && slices.Contains(sec.Hosts, "*.anthropic.com") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the proxy does not have alice's token for Anthropic: %+v", e.fr.Instances[x.DriverRef].Secrets)
	}
	if e.fr.LastEnv["GIT_AUTHOR_EMAIL"] != "alice@example.com" || e.fr.LastEnv["CODEX_HOME"] != "/opt/cot/auth/codex" {
		t.Fatalf("env: %v", e.fr.LastEnv)
	}
	if _, err := e.svc.SandboxExec(ctx, e.bob, "s", ExecReq{Command: []string{"env"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fr.LastEnv["CLAUDE_CODE_OAUTH_TOKEN"]; ok {
		t.Fatal("alice's token leaked into bob's sandbox")
	}
	// Audit never contains the token.
	evs, _ := e.svc.ListAudit(ctx, e.admin, 100)
	for _, ev := range evs {
		if slices.Contains([]string{ev.DetailsJSON, ev.ResourceID}, "sk-ant-oat01-alice") {
			t.Fatal("token in audit log")
		}
	}
}

func TestQuota(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	for _, n := range []string{"a", "b"} {
		if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "c"}); !errors.Is(err, store.ErrQuota) {
		t.Fatalf("quota: %v", err)
	}
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "a", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "c"}); err != nil {
		t.Fatalf("after stop: %v", err)
	}
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "a", true); !errors.Is(err, store.ErrQuota) {
		t.Fatalf("restart over quota: %v", err)
	}
}

func TestSetTailscaleLogin(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.svc.SetTailscaleLogin(ctx, e.alice, "alice", "alice@example.com"); err == nil {
		t.Fatal("a member set a login")
	}
	u, err := e.svc.SetTailscaleLogin(ctx, e.admin, "alice", " Alice@Example.com ")
	if err != nil || u.TailscaleLogin != "alice@example.com" {
		t.Fatalf("%+v %v", u, err)
	}
	for id, login := range map[string]string{"bob": "alice@example.com", "alice": "alice"} {
		if _, err := e.svc.SetTailscaleLogin(ctx, e.admin, id, login); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s as %q: %v", id, login, err)
		}
	}
	if _, err := e.svc.SetTailscaleLogin(ctx, e.admin, "alice", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Store.UserByTailscaleLogin(ctx, "alice@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a removed login still works: %v", err)
	}
	// Without a uid, the login is the only way in.
	if _, err := e.svc.AddUser(ctx, e.admin, AddUserReq{ID: "carol", TailscaleLogin: "carol@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetTailscaleLogin(ctx, e.admin, "carol", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("locked out: %v", err)
	}
}

func TestSetSignInEmail(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.svc.SetSignInEmail(ctx, e.alice, "alice", "alice@example.com"); err == nil {
		t.Fatal("a member set an email")
	}
	u, err := e.svc.SetSignInEmail(ctx, e.admin, "alice", " Alice@Example.com ")
	if err != nil || u.SignInEmail != "alice@example.com" {
		t.Fatalf("%+v %v", u, err)
	}
	for id, email := range map[string]string{"bob": "alice@example.com", "alice": "alice", "carol": "a@b"} {
		if _, err := e.svc.SetSignInEmail(ctx, e.admin, id, email); err == nil {
			t.Fatalf("%s as %q", id, email)
		}
	}
	// A new email ends the browser sessions of the old.
	_ = e.svc.Store.AddWebSession(ctx, &store.WebSession{TokenHash: "h1", UserID: "alice", ExpiresAt: "9999-01-01T00:00:00Z"})
	if _, err := e.svc.SetSignInEmail(ctx, e.admin, "alice", "alice@new.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Store.WebSessionUser(ctx, "h1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("the session outlived its email")
	}
	// The email alone can be the way in.
	if _, err := e.svc.AddUser(ctx, e.admin, AddUserReq{ID: "dave", SignInEmail: "dave@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetSignInEmail(ctx, e.admin, "dave", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("locked out: %v", err)
	}
	_ = e.svc.Store.AddWebSession(ctx, &store.WebSession{TokenHash: "h2", UserID: "dave", ExpiresAt: "9999-01-01T00:00:00Z"})
	if _, err := e.svc.RemoveUser(ctx, e.admin, "dave"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Store.WebSessionUser(ctx, "h2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("an offboarded user is still signed in")
	}
}

func TestOffboarding(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	if _, err := e.svc.SetToken(ctx, e.alice, "gh", "ghp_x", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetToken(ctx, e.bob, "gh", "ghp_y", ""); err != nil {
		t.Fatal(err)
	}
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: "w"})
	if err != nil {
		t.Fatal(err)
	}
	// Alice solely maintains myapp: offboarding must wait for reassignment.
	if _, err := e.svc.RemoveUser(ctx, e.admin, "alice"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("offboarded a sole maintainer: %v", err)
	}
	if _, err := e.svc.SetMaintainer(ctx, e.admin, "myapp", "bob", true); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.RemoveUser(ctx, e.admin, "alice")
	if err != nil || len(res.SandboxesDestroyed) != 1 || len(res.Errors) != 0 {
		t.Fatalf("offboard: %+v %v", res, err)
	}
	if _, ok := e.fr.Instances[x.DriverRef]; ok {
		t.Fatal("sandbox survived offboarding")
	}
	if keys := e.fr.VaultKeys(); !slices.Equal(keys, []string{"bob/gh/token"}) {
		t.Fatalf("vault after offboarding: %v", keys)
	}
	if _, err := e.svc.Store.UserByUnixUID(ctx, 2001); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("offboarded uid still authenticates: %v", err)
	}
	env, _ := e.svc.GetEnvironment(ctx, e.bob, "myapp")
	if !slices.Equal(env.Maintainers, []string{"bob"}) {
		t.Fatalf("maintainers: %v", env.Maintainers)
	}
}
