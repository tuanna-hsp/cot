package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestSecrets(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	e.environment(t, e.alice, "other")
	set := func(u *store.User, scope, env, name, value string) error {
		_, err := e.svc.SetSecret(ctx, u, SecretReq{Scope: scope, Environment: env, Name: name, Value: value})
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(set(e.admin, "team", "", "A", "team-value"))
	must(set(e.admin, "team", "", "B", "team-value"))
	must(set(e.admin, "team", "", "C", "team-value"))
	must(set(e.admin, "environment", "myapp", "B", "environment-value"))
	must(set(e.admin, "environment", "myapp", "C", "environment-value"))
	must(set(e.admin, "environment", "other", "A", "wrong"))
	must(set(e.alice, "personal", "", "C", "alice-value"))
	must(set(e.bob, "personal", "", "A", "bob-value"))

	// Even an environment's maintainer does not change what others get.
	for _, err := range []error{set(e.alice, "team", "", "X", "x"), set(e.alice, "environment", "myapp", "X", "x"),
		e.svc.DeleteSecret(ctx, e.alice, SecretReq{Scope: "team", Name: "A"})} {
		if !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("member: %v", err)
		}
	}
	for _, n := range []string{"", "1A", "A-B", "PATH", "gh_token", "CODEX_HOME", "LD_PRELOAD", "GIT_DIR", "COT_X"} {
		if err := set(e.alice, "personal", "", n, "x"); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", n, err)
		}
	}
	for _, v := range []string{"", "a\x00b", strings.Repeat("x", maxSecret+1)} {
		if err := set(e.alice, "personal", "", "X", v); !errors.Is(err, ErrInvalid) {
			t.Errorf("value of %d bytes: %v", len(v), err)
		}
	}

	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp"})
	must(err)
	env := e.svc.sandboxEnv(ctx, e.alice, x)
	if env["A"] != "team-value" || env["B"] != "environment-value" || env["C"] != "alice-value" {
		t.Fatalf("env: %v", env)
	}
	if got := e.svc.redact(env, "x alice-value y"); strings.Contains(got, "alice") {
		t.Fatalf("redacted: %q", got)
	}

	// Nobody can read a value back, and others' names stay private.
	l, err := e.svc.ListSecrets(ctx, e.alice)
	must(err)
	b, _ := json.Marshal(l)
	if len(l) != 7 || bytes.Contains(b, []byte("value")) || bytes.Contains(b, []byte("bob")) {
		t.Fatalf("list: %s", b)
	}
	for _, s := range l {
		if bytes.Contains(s.Sealed, []byte("value")) {
			t.Fatal("stored in the clear")
		}
	}
	audit, err := e.svc.ListAudit(ctx, e.admin, 100)
	must(err)
	if b, _ := json.Marshal(audit); bytes.Contains(b, []byte("-value")) || !bytes.Contains(b, []byte("secret.set")) {
		t.Fatalf("audit: %s", b)
	}

	must(e.svc.DeleteSecret(ctx, e.alice, SecretReq{Scope: "personal", Name: "C"}))
	if env := e.svc.sandboxEnv(ctx, e.alice, x); env["C"] != "environment-value" {
		t.Fatalf("env: %v", env)
	}
	if err := e.svc.DeleteSecret(ctx, e.alice, SecretReq{Scope: "personal", Name: "A"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted bob's: %v", err)
	}

	// With another key they are left out, and reported.
	good := e.svc.Secrets
	e.svc.Secrets, _ = seal.New(bytes.Repeat([]byte{1}, 32))
	if env, bad := e.svc.secretEnv(ctx, e.alice.ID, x.EnvironmentID); len(env) != 0 || len(bad) != 5 {
		t.Fatalf("other key: %v %v", env, bad)
	}
	e.svc.Secrets = good

	if _, err := e.svc.RemoveUser(ctx, e.admin, "bob"); err != nil {
		t.Fatal(err)
	}
	must(e.svc.DeleteEnvironment(ctx, e.alice, "other"))
	if n, _ := e.svc.Store.CountSecrets(ctx); n != 5 {
		t.Fatalf("%d secrets left", n)
	}
}
