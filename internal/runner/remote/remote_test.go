package remote

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
)

// echoAgent answers DialAgent with a connection that echoes lines.
type echoAgent struct{ *fake.Runner }

func (echoAgent) DialAgent(ctx context.Context, ref string) (net.Conn, error) {
	if ref != "sbx-1" {
		return nil, runner.ErrNotFound
	}
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		br := bufio.NewReader(b)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if _, err := io.WriteString(b, "agent: "+line); err != nil {
				return
			}
		}
	}()
	return a, nil
}

func setup(t *testing.T) (*fake.Runner, *Server, *Client) {
	t.Helper()
	fr := fake.New()
	srv := &Server{R: echoAgent{fr}, Secret: "s3cret", Harnesses: harness.Builtin()}
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return fr, srv, NewClient("box", strings.TrimPrefix(hs.URL, "http://"), "s3cret", nil)
}

func TestCalls(t *testing.T) {
	fr, _, c := setup(t)
	ctx := context.Background()
	if err := c.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Ref: "env-a", Image: "debian/12"}); err != nil {
		t.Fatal(err)
	}
	fr.AddEnvironmentFile("env-a", "/root/.ssh/id_ed25519")
	var scan *runner.ScanError
	if _, err := c.Snapshot(ctx, runner.SnapshotReq{EnvironmentRef: "env-a", Label: "v1"}); !errors.As(err, &scan) || scan.Findings[0].Path != "/root/.ssh/id_ed25519" {
		t.Fatalf("snapshot with a key: %v", err)
	}
	res, err := c.Snapshot(ctx, runner.SnapshotReq{EnvironmentRef: "env-a", Label: "v1", AllowPaths: []string{"/root/.ssh/id_ed25519"}})
	if err != nil || res.Ref != "env-a/v1" {
		t.Fatalf("snapshot: %+v %v", res, err)
	}
	codex, _ := harness.Builtin().Get("codex")
	if _, err := c.Clone(ctx, runner.CloneReq{Ref: "sbx-1", SnapshotRef: "env-a/v1", Owner: "alice", Creds: []harness.Harness{codex}, AgentToken: "t"}); err != nil {
		t.Fatal(err)
	}
	if fr.Instances["sbx-1"].Mounts["codex"] != "alice" || fr.Instances["sbx-1"].Token != "t" {
		t.Fatalf("clone: %+v", fr.Instances["sbx-1"])
	}
	sec := []egress.Secret{{Placeholder: "p", Value: "v", Hosts: []string{"api.test"}}}
	if err := c.SetSecrets(ctx, "sbx-1", sec); err != nil || len(fr.Instances["sbx-1"].Secrets) != 1 || fr.Instances["sbx-1"].Secrets[0].Value != "v" {
		t.Fatalf("secrets: %v %+v", err, fr.Instances["sbx-1"].Secrets)
	}
	if err := c.Stop(ctx, "nope"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatalf("missing instance: %v", err)
	}
	if _, err := c.ReadVaultFile(ctx, "alice", "gh", "token"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing vault file: %v", err)
	}
	if err := c.WriteVaultFile(ctx, "alice", "gh", "token", []byte("ghp_x")); err != nil {
		t.Fatal(err)
	}
	if b, err := c.ReadVaultFile(ctx, "alice", "gh", "token"); err != nil || string(b) != "ghp_x" {
		t.Fatalf("vault file: %q %v", b, err)
	}
	if !c.HasVaultFile(ctx, "alice", "gh", "token") || c.HasVaultFile(ctx, "bob", "gh", "token") {
		t.Fatal("HasVaultFile")
	}
	if err := c.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": []byte("{}"), "config.toml": []byte("y")}); err != nil {
		t.Fatal(err)
	}
	if err := c.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": nil}); err != nil {
		t.Fatal(err)
	}
	if files, err := c.ExportVault(ctx, "alice", "codex", []string{"auth.json", "config.toml"}); err != nil || len(files) != 1 || string(files["config.toml"]) != "y" {
		t.Fatalf("export: %v %v", files, err)
	}
	fr.ExecHook = func(ref string, req runner.ExecReq) (runner.ExecResult, error) {
		return runner.ExecResult{Stdout: ref + " " + strings.Join(req.Command, " ") + " " + req.Stdin, Exit: 3}, nil
	}
	if r, err := c.Exec(ctx, "sbx-1", runner.ExecReq{Command: []string{"cat"}, Stdin: "in"}); err != nil || r.Stdout != "sbx-1 cat in" || r.Exit != 3 {
		t.Fatalf("exec: %+v %v", r, err)
	}
	if xs, err := c.ListInstances(ctx); err != nil || len(xs) != 2 {
		t.Fatalf("instances: %v %v", xs, err)
	}
}

func TestWrongSecret(t *testing.T) {
	_, _, c := setup(t)
	c.Secret = "guess"
	if _, err := c.Capabilities(context.Background()); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, err := c.DialAgent(context.Background(), "sbx-1"); err == nil {
		t.Fatal("dialed the agent with a wrong secret")
	}
}

func TestStreams(t *testing.T) {
	fr, _, c := setup(t)
	ctx := context.Background()
	conn, err := c.DialAgent(ctx, "sbx-1")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "hello\n")
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || line != "agent: hello\n" {
		t.Fatalf("agent: %q %v", line, err)
	}
	conn.Close()
	if _, err := c.DialAgent(ctx, "sbx-2"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatalf("missing agent: %v", err)
	}

	resized := make(chan runner.WindowSize, 1)
	fr.AttachHook = func(ctx context.Context, req runner.AttachReq, stream io.ReadWriter) (int, error) {
		// Like a terminal, it reads input all the time; a blocked input
		// would hold up resizes behind it.
		br := bufio.NewReader(stream)
		line, err := br.ReadString('\n')
		if err != nil {
			return -1, err
		}
		select {
		case ws := <-req.Resize:
			resized <- ws
		case <-time.After(5 * time.Second):
			return -1, errors.New("no resize")
		}
		io.WriteString(stream, "got "+line)
		return 7, nil
	}
	rs := make(chan runner.WindowSize, 1)
	rs <- runner.WindowSize{Width: 120, Height: 40}
	pr, pw := io.Pipe()
	var out strings.Builder
	go func() { io.WriteString(pw, "typed\n") }()
	code, err := c.Attach(ctx, "sbx-1", runner.AttachReq{Command: []string{"bash"}, Resize: rs}, struct {
		io.Reader
		io.Writer
	}{pr, &out})
	if err != nil || code != 7 || out.String() != "got typed\n" {
		t.Fatalf("attach: %d %v %q", code, err, out.String())
	}
	if ws := <-resized; ws.Width != 120 || ws.Height != 40 {
		t.Fatalf("resize: %+v", ws)
	}
}

func TestEvents(t *testing.T) {
	_, srv, c := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan Event, 8)
	go c.Events(ctx, func(ev Event) { got <- ev })
	// The stream starts with hello, so the subscription is in place.
	if ev := <-got; ev.Type != "hello" || ev.Boot == "" {
		t.Fatalf("first event: %+v", ev)
	}
	for {
		srv.Publish(Event{Type: "egress_denied", Ref: "sbx-1", Host: "evil.example"})
		select {
		case ev := <-got:
			if ev.Host != "evil.example" || ev.Ref != "sbx-1" {
				t.Fatalf("event: %+v", ev)
			}
			return
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("no event")
		}
	}
}
