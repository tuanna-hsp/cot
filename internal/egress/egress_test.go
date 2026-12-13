package egress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAllows(t *testing.T) {
	p := Policy{Restricted: true, Allow: []string{"github.com", "*.npmjs.org"}}
	for host, want := range map[string]bool{
		"github.com": true, "GitHub.com.": true, "api.github.com": false,
		"registry.npmjs.org": true, "npmjs.org": false, "evilnpmjs.org": false, "example.com": false,
	} {
		if got := p.Allows(host); got != want {
			t.Errorf("Allows(%q) = %v, want %v", host, got, want)
		}
	}
	if !(Policy{}).Allows("anything.example") {
		t.Error("an open policy must allow every host")
	}
}

func TestNormalize(t *testing.T) {
	got, err := Normalize([]string{" GitHub.com ", "*.npmjs.org", "", "github.com", "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "*.npmjs.org,10.0.0.1,github.com" {
		t.Errorf("got %v", got)
	}
	for _, bad := range []string{"https://github.com", "github.com/x", "github.com:443", "*", "*.com", "a..b", "-a.com", "*.*.x.com"} {
		if _, err := Normalize([]string{bad}); err == nil {
			t.Errorf("Normalize(%q) accepted it", bad)
		}
	}
}

// fixture serves a proxy whose only real upstream is an httptest server,
// reached under made-up public addresses.
func fixture(t *testing.T, pol Policy) (string, *[]string) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello from "+r.Host)
	}))
	t.Cleanup(up.Close)
	var mu sync.Mutex
	var denied []string
	p := &Proxy{
		Deny: func() []netip.Prefix { return ParsePrefixes([]string{"10.78.0.0/24", "100.64.0.0/10"}) },
		Denied: func(ref, host string) {
			mu.Lock()
			defer mu.Unlock()
			denied = append(denied, ref+" "+host)
		},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "allowed.test":
				return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
			case "inside.test":
				return []netip.Addr{netip.MustParseAddr("10.78.0.7")}, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
		},
	}
	sock := filepath.Join(t.TempDir(), "egress.sock")
	if err := p.Serve("sbx-1", sock, pol); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop("sbx-1") })
	return sock, &denied
}

func get(t *testing.T, sock, rawURL string) (int, string) {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req, _ := http.NewRequest("GET", rawURL, nil)
	if err := req.WriteProxy(c); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func connect(t *testing.T, sock, hostport string) (int, string) {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "CONNECT "+hostport+" HTTP/1.1\r\nHost: "+hostport+"\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// Plain HTTP through the tunnel stands in for TLS.
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: "+hostport+"\r\nConnection: close\r\n\r\n")
	inner, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(inner.Body)
	return 200, string(b)
}

func TestProxy(t *testing.T) {
	sock, denied := fixture(t, Policy{Restricted: true, Allow: []string{"allowed.test", "inside.test", "127.0.0.1"}})

	if code, body := get(t, sock, "http://allowed.test/x"); code != 200 || body != "hello from allowed.test" {
		t.Errorf("allowed GET: %d %q", code, body)
	}
	if code, body := connect(t, sock, "allowed.test:443"); code != 200 || body != "hello from allowed.test:443" {
		t.Errorf("allowed CONNECT: %d %q", code, body)
	}
	if code, body := connect(t, sock, "blocked.test:443"); code != 403 || !strings.Contains(body, "allowlist") {
		t.Errorf("blocked CONNECT: %d %q", code, body)
	}
	if code, _ := get(t, sock, "http://blocked.test/"); code != 403 {
		t.Errorf("blocked GET: %d", code)
	}
	// Allowed names that point at a sandbox, or the host's loopback, stay off limits.
	if code, body := connect(t, sock, "inside.test:443"); code != 403 || !strings.Contains(body, "tailnet") {
		t.Errorf("CONNECT to a denied address: %d %q", code, body)
	}
	if code, _ := connect(t, sock, "127.0.0.1:7780"); code != 403 {
		t.Errorf("CONNECT to loopback: %d", code)
	}
	if strings.Join(*denied, ",") != "sbx-1 blocked.test" {
		t.Errorf("denied reports: %v (once per host)", *denied)
	}
}

func TestOpenPolicyStillGuardsAddresses(t *testing.T) {
	sock, _ := fixture(t, Policy{})
	if code, _ := connect(t, sock, "anything.test:443"); code != 502 {
		t.Errorf("unknown host: %d", code)
	}
	if code, _ := connect(t, sock, "[::1]:22"); code != 403 {
		t.Errorf("loopback: %d", code)
	}
}
