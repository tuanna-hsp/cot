package api_test

import (
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/store"
)

// A long session's history is compressed when the browser accepts it, and
// stays readable as a stream.
func TestSessionEventsGzip(t *testing.T) {
	_, st, sock := serveStore(t, os.Getuid())
	ctx := context.Background()
	if err := st.CreateSandbox(ctx, &store.Sandbox{ID: "x1", RunnerID: "local", OwnerUserID: "admin", Name: "x", Status: "running"}, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, &store.Session{ID: "s1", SandboxID: "x1", OwnerUserID: "admin", HarnessID: "codex", Status: "idle"}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := st.AppendSessionEvent(ctx, "s1", &store.SessionEvent{Kind: "agent.message", Payload: []byte(`{"text":"` + strings.Repeat("hello ", 200) + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	hc := &http.Client{Transport: &http.Transport{
		DisableCompression: true, // read the encoding as sent
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
	read := func(gz bool) (string, string) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://cot/api/v1/sessions/s1/events?after=1", nil)
		req.Header.Set("X-Cot-Request", "1")
		if gz {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("status %d: %s", res.StatusCode, b)
		}
		var body io.Reader = res.Body
		if res.Header.Get("Content-Encoding") == "gzip" {
			z, err := gzip.NewReader(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			body = z
		}
		// The stream stays open: read up to "ready", which must arrive unasked.
		var got strings.Builder
		sc := bufio.NewScanner(body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			got.WriteString(sc.Text() + "\n")
			if sc.Text() == "event: ready" {
				break
			}
		}
		return res.Header.Get("Content-Encoding"), got.String()
	}
	for _, gz := range []bool{false, true} {
		enc, got := read(gz)
		if want := map[bool]string{true: "gzip"}[gz]; enc != want {
			t.Errorf("gzip %v: Content-Encoding %q, want %q", gz, enc, want)
		}
		if strings.Contains(got, "id: 1\n") || !strings.Contains(got, "id: 2\n") || !strings.Contains(got, "id: 3\n") || !strings.HasSuffix(got, "event: ready\n") {
			t.Errorf("gzip %v: got\n%s", gz, got)
		}
	}
}
