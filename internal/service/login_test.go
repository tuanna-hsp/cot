package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

const testToken = "sk-ant-oat01-" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"

func TestFindToken(t *testing.T) {
	wrapped := testToken[:40] + "\r\n" + testToken[40:80] + "\r\n" + testToken[80:] + "\r\n"
	for name, c := range map[string]struct {
		out   string
		width int
		want  string
	}{
		"plain":           {"Your OAuth token:\r\n\x1b[32m" + testToken + "\x1b[0m\r\nStore it securely.\r\n", 120, testToken},
		"cursor spacing":  {"\x1b[2C" + testToken + "\x1b[1CStore\r\n", 200, testToken},
		"last one wins":   {"sk-ant-oat01-oldoldoldoldoldoldoldold\n" + testToken + "\n", 200, testToken},
		"wrapped":         {wrapped, 40, testToken},
		"not wrapped":     {testToken[:40] + "\r\nStore this token\r\n", 80, testToken[:40]},
		"link around":     {"\x1b]8;;https://x\x07link\x1b]8;;\x07 " + testToken + "\n", 200, testToken},
		"too short":       {"sk-ant-oat01-ab\n", 80, ""},
		"none":            {"Paste code here if prompted\n> ", 80, ""},
		"after prompt cr": {"> \r" + testToken + "\r\n", 200, testToken},
	} {
		if got := findToken([]byte(c.out), "sk-ant-oat", c.width); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// signIn runs a sign-in with the given CLI behaviour and returns its exit code
// and what the user saw.
func signIn(t *testing.T, e *env, u *store.User, id string, cli func(req runner.AttachReq, w io.Writer)) (int, string) {
	t.Helper()
	e.fr.AttachHook = func(_ context.Context, req runner.AttachReq, stream io.ReadWriter) (int, error) {
		cli(req, stream)
		return 0, nil
	}
	f, err := e.svc.Login(context.Background(), u, id, LoginReq{Width: 200, Height: 40})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := f(context.Background(), &rw{strings.NewReader(""), &out})
	if err != nil {
		t.Fatal(err)
	}
	return code, out.String()
}

func TestLoginSavesThePrintedToken(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	var cmd []string
	code, out := signIn(t, e, e.alice, "claude", func(req runner.AttachReq, w io.Writer) {
		cmd = req.Command
		io.WriteString(w, "Your OAuth token (valid for 1 year):\r\n"+testToken+"\r\n")
	})
	if code != 0 || !strings.Contains(out, "Signed in to Claude Code") {
		t.Fatalf("exit %d: %q", code, out)
	}
	if strings.Join(cmd[len(cmd)-2:], " ") != "claude setup-token" {
		t.Fatalf("ran %q", cmd)
	}
	tok, err := e.fr.ReadVaultFile(ctx, "alice", "claude", harness.TokenFile)
	if err != nil || strings.TrimSpace(string(tok)) != testToken {
		t.Fatalf("vault: %q %v", tok, err)
	}
	if xs, _ := e.svc.ListSandboxes(ctx, e.alice); len(xs) != 0 {
		t.Fatalf("the sign-in sandbox was left: %+v", xs)
	}
	if is, _ := e.fr.ListInstances(ctx); len(is) != 1 { // the environment only
		t.Fatalf("instances left: %v", is)
	}

	// A sign-in that never printed a token saves nothing.
	code, out = signIn(t, e, e.bob, "claude", func(_ runner.AttachReq, w io.Writer) { io.WriteString(w, "Login cancelled\r\n") })
	if code == 0 || !strings.Contains(out, "nothing was saved") {
		t.Fatalf("exit %d: %q", code, out)
	}
	if e.fr.HasVaultFile(ctx, "bob", "claude", harness.TokenFile) {
		t.Fatal("saved a token for bob")
	}
}

func TestLoginKeepsADirectoryLogin(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	code, out := signIn(t, e, e.alice, "codex", func(req runner.AttachReq, _ io.Writer) {
		if req.Env["CODEX_HOME"] != "/opt/cot/auth/codex" {
			t.Errorf("CODEX_HOME = %q", req.Env["CODEX_HOME"])
		}
		if len(req.Env) != 1 {
			t.Errorf("a sign-in got other variables: %v", req.Env)
		}
		// The CLI writes its login into the mounted vault.
		_ = e.fr.WriteVaultFile(ctx, "alice", "codex", "auth.json", []byte("{}"))
	})
	if code != 0 || !strings.Contains(out, "Signed in to Codex") {
		t.Fatalf("exit %d: %q", code, out)
	}
	st, _ := e.svc.ListAuth(ctx, e.alice)
	for _, s := range st {
		if s.ID == "codex" && (s.Connection == nil || s.Connection.Status != "unverified") {
			t.Fatalf("codex: %+v", s.Connection)
		}
	}

	code, out = signIn(t, e, e.bob, "codex", func(runner.AttachReq, io.Writer) {})
	if code == 0 || !strings.Contains(out, "did not finish") {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestLoginRefusals(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.svc.Login(ctx, e.alice, "claude", LoginReq{}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no environment has Claude Code") {
		t.Fatalf("without an environment: %v", err)
	}
	e.fr.ExecHook = func(string, runner.ExecReq) (runner.ExecResult, error) {
		return runner.ExecResult{Stdout: "agent codex\nchecked\n"}, nil
	}
	e.environment(t, e.alice, "myapp")
	if _, err := e.svc.Login(ctx, e.alice, "claude", LoginReq{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the only environment lacks claude: %v", err)
	}
	if _, err := e.svc.Login(ctx, e.alice, "codex", LoginReq{}); err != nil {
		t.Fatal(err)
	}
	// An environment known to have the agent wins over a newer, unknown one.
	e.fr.ExecHook = func(string, runner.ExecReq) (runner.ExecResult, error) { return runner.ExecResult{}, errors.New("no") }
	e.environment(t, e.alice, "unknown")
	if env, err := e.svc.loginEnvironment(ctx, e.alice, e.svc.Harnesses["codex"]); err != nil || env != "myapp" {
		t.Fatalf("picked %q %v", env, err)
	}
	if env, err := e.svc.loginEnvironment(ctx, e.alice, e.svc.Harnesses["claude"]); err != nil || env != "unknown" {
		t.Fatalf("without a known one: %q %v", env, err)
	}
	if _, err := e.svc.Login(ctx, e.alice, "gh", LoginReq{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("gh has no sign-in: %v", err)
	}
	if _, err := e.svc.Login(ctx, nil, "claude", LoginReq{}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("anonymous: %v", err)
	}
}

func TestLoginWithoutTheCLI(t *testing.T) {
	e := setup(t)
	e.environment(t, e.alice, "myapp")
	e.fr.AttachHook = func(context.Context, runner.AttachReq, io.ReadWriter) (int, error) { return 127, nil }
	f, err := e.svc.Login(context.Background(), e.alice, "codex", LoginReq{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, _ := f(context.Background(), &rw{strings.NewReader(""), &out})
	if code == 0 || !strings.Contains(out.String(), "The environment myapp does not have Codex") {
		t.Fatalf("exit %d: %q", code, out.String())
	}
}
