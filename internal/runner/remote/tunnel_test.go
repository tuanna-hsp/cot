package remote

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
)

// TestTunnel runs a runner that connects out to cotd, and calls it through
// that connection.
func TestTunnel(t *testing.T) {
	fr := fake.New()
	srv := &Server{R: echoAgent{fr}, Secret: "s3cret", Harnesses: harness.Builtin()}
	got := make(chan *yamux.Session, 2)
	cotd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := ParseTunnelAuth(r.Header.Get("Authorization"))
		if r.URL.Path != TunnelPath || !ok || id != "r1" || secret != "s3cret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		sess, err := AcceptTunnel(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		got <- sess
	}))
	defer cotd.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan error, 1)
	go func() { done <- ServeTunnel(ctx, cotd.URL, "r1", "s3cret", srv.Handler(), log) }()

	var sess *yamux.Session
	select {
	case sess = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not connect")
	}
	c := NewClient("box", "runner", "s3cret", func(context.Context, string, string) (net.Conn, error) { return sess.Open() })
	if _, err := c.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Ref: "env-a", Image: "debian/12"}); err != nil || fr.Instances["env-a"] == nil {
		t.Fatalf("call through the tunnel: %v", err)
	}
	// Streams, as for the agent's connection.
	conn, err := c.DialAgent(ctx, "sbx-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "hi\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "agent: hi\n" {
		t.Fatalf("%q %v", line, err)
	}
	conn.Close()

	// A dropped connection comes back by itself.
	sess.Close()
	select {
	case sess = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not connect again")
	}
	if _, err := c.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeTunnel did not stop")
	}
}

func TestTunnelURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://cot.example.com":  "wss://cot.example.com" + TunnelPath,
		"https://cot.example.com/": "wss://cot.example.com" + TunnelPath,
		"http://cot:7780":          "ws://cot:7780" + TunnelPath,
		"ftp://cot":                "",
		"cot.example.com":          "",
	} {
		got, err := TunnelURL(in)
		if (want == "") != (err != nil) || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
}
