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

	"github.com/sugetek/cot/internal/audit"
	"github.com/sugetek/cot/internal/authz"
	"github.com/sugetek/cot/internal/harness"
	"github.com/sugetek/cot/internal/runner/fake"
	"github.com/sugetek/cot/internal/seal"
	"github.com/sugetek/cot/internal/store"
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
	if err := svc.RegisterRunner(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "root", 0); err != nil {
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

func (e *env) template(t *testing.T, owner *store.User, name string) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.svc.CreateTemplate(ctx, owner, CreateTemplateReq{Name: name}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, owner, CreateSnapshotReq{Template: name}); err != nil {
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

func TestTemplateGovernance(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.template(t, e.alice, "myapp")

	// Bob is not a maintainer.
	if _, err := e.svc.LockTemplate(ctx, e.bob, "myapp"); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer locked: %v", err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, e.bob, CreateSnapshotReq{Template: "myapp"}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer snapshotted: %v", err)
	}
	if _, err := e.svc.TemplateShell(ctx, e.bob, "myapp", ShellReq{}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("non-maintainer shell: %v", err)
	}
	// Alice locks; once bob is a maintainer he still can't snapshot or shell.
	if _, err := e.svc.LockTemplate(ctx, e.alice, "myapp"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetMaintainer(ctx, e.alice, "myapp", "bob", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, e.bob, CreateSnapshotReq{Template: "myapp"}); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("snapshot under someone else's lock: %v", err)
	}
	if _, err := e.svc.TemplateShell(ctx, e.bob, "myapp", ShellReq{}); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("shell under someone else's lock: %v", err)
	}
	if _, err := e.svc.UnlockTemplate(ctx, e.bob, "myapp", true); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member broke a lock: %v", err)
	}
	if _, err := e.svc.UnlockTemplate(ctx, e.admin, "myapp", true); err != nil {
		t.Fatalf("admin break lock: %v", err)
	}
	// Snapshot takes and then releases the lock.
	sn, err := e.svc.CreateSnapshot(ctx, e.bob, CreateSnapshotReq{Template: "myapp"})
	if err != nil || sn.Label != "v2" {
		t.Fatalf("snapshot: %+v %v", sn, err)
	}
	tpl, _ := e.svc.GetTemplate(ctx, e.bob, "myapp")
	if tpl.LockHolder != "" {
		t.Fatalf("lock not released after snapshot: %s", tpl.LockHolder)
	}
}

func TestCredentialScanBlocksAndAdminOverride(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.template(t, e.alice, "myapp")
	e.fr.AddTemplateFile("tpl-myapp", "/home/dev/.codex/auth.json")

	_, err := e.svc.CreateSnapshot(ctx, e.alice, CreateSnapshotReq{Template: "myapp"})
	var sf ScanFailed
	if !errors.As(err, &sf) || len(sf.Findings) != 1 {
		t.Fatalf("scan did not block: %v", err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, e.alice, CreateSnapshotReq{Template: "myapp", AllowPaths: []string{"/home/dev/.codex/auth.json"}, Reason: "x"}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member overrode scan: %v", err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, e.admin, CreateSnapshotReq{Template: "myapp", AllowPaths: []string{"/home/dev/.codex/auth.json"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("override without reason: %v", err)
	}
	// The failed attempt left alice holding the lock; the admin must break it.
	if _, err := e.svc.UnlockTemplate(ctx, e.admin, "myapp", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateSnapshot(ctx, e.admin, CreateSnapshotReq{Template: "myapp", AllowPaths: []string{"/home/dev/.codex/auth.json"}, Reason: "dummy test fixture"}); err != nil {
		t.Fatalf("admin override: %v", err)
	}
}

func TestSandboxesAreOwnerOnly(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.template(t, e.alice, "myapp")
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: "work"})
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
	if _, err := e.svc.CreateSandbox(ctx, e.bob, CloneReq{Template: "myapp", Name: "work"}); err != nil {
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
	e.template(t, e.alice, "myapp")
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
		if _, err := e.svc.CreateSandbox(ctx, u, CloneReq{Template: "myapp", Name: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.SandboxExec(ctx, e.alice, "s", ExecReq{Command: []string{"env"}}); err != nil {
		t.Fatal(err)
	}
	if got := e.fr.LastEnv["CLAUDE_CODE_OAUTH_TOKEN"]; got != "sk-ant-oat01-alice" {
		t.Fatalf("alice's token in her sandbox = %q", got)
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
	e.template(t, e.alice, "myapp")
	for _, n := range []string{"a", "b"} {
		if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: "c"}); !errors.Is(err, store.ErrQuota) {
		t.Fatalf("quota: %v", err)
	}
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "a", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: "c"}); err != nil {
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

func TestOffboarding(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.template(t, e.alice, "myapp")
	if _, err := e.svc.SetToken(ctx, e.alice, "gh", "ghp_x", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetToken(ctx, e.bob, "gh", "ghp_y", ""); err != nil {
		t.Fatal(err)
	}
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: "w"})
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
	tpl, _ := e.svc.GetTemplate(ctx, e.bob, "myapp")
	if !slices.Equal(tpl.Maintainers, []string{"bob"}) {
		t.Fatalf("maintainers: %v", tpl.Maintainers)
	}
}
