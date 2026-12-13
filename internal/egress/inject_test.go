package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlaceholder(t *testing.T) {
	key := []byte("k")
	real := "sk-ant-oat01-" + strings.Repeat("a", 90)
	ph := Placeholder(key, "sbx-1", real)
	if !strings.HasPrefix(ph, "sk-ant-oat01-cotph") || strings.Contains(ph, "aaaa") || len(ph) != len(real) {
		t.Fatalf("placeholder %q", ph)
	}
	if Placeholder(key, "sbx-1", real) != ph || Placeholder(key, "sbx-2", real) == ph || Placeholder([]byte("j"), "sbx-1", real) == ph {
		t.Fatal("placeholders are not stable per sandbox and key")
	}
	if p := Placeholder(key, "x", "ghp_short"); !strings.HasPrefix(p, "ghp_cotph") {
		t.Fatalf("short token: %q", p)
	}
	// Separators in the secret part are no prefix.
	if p := Placeholder(key, "x", "AIzaSyD-9tSrke72PouQMnMX-a7eZSW0jkFMBWY"); !strings.HasPrefix(p, "AIzacotph") {
		t.Fatalf("gemini key: %q", p)
	}
	if p := Placeholder(key, "x", "abc_def-ghi"); !strings.HasPrefix(p, "cotph") {
		t.Fatalf("unknown key: %q", p)
	}
}

// TestIntercept checks that a sandbox's placeholder becomes the secret on
// the way to its host only.
func TestIntercept(t *testing.T) {
	seen := make(chan *http.Request, 8)
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		fmt.Fprintf(w, "hi %s", r.Host)
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())

	dir := filepath.Join(t.TempDir(), "ca")
	ca, err := LoadCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := LoadCA(dir); err != nil || string(again.PEM()) != string(ca.PEM()) {
		t.Fatalf("load the CA again: %v", err)
	}
	upAddr := up.Listener.Addr().String()
	p := &Proxy{
		CA: ca, UpstreamTLS: &tls.Config{RootCAs: roots, ServerName: "example.com"},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upAddr)
		},
	}
	sock := filepath.Join(t.TempDir(), "p.sock")
	if err := p.Serve("sbx-1", sock, Policy{}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop("sbx-1")
	const ph, secret = "tok_cotphPLACE", "tok_REAL"
	p.SetSecrets("sbx-1", []Secret{{Placeholder: ph, Value: secret, Hosts: []string{"api.test", "*.git.test"}}})

	sandboxRoots := x509.NewCertPool()
	sandboxRoots.AppendCertsFromPEM(ca.PEM())
	client := func(h2 bool) *http.Client {
		return &http.Client{Transport: &http.Transport{
			Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "proxy"}),
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
			TLSClientConfig:   &tls.Config{RootCAs: sandboxRoots},
			ForceAttemptHTTP2: h2,
		}}
	}
	for _, h2 := range []bool{false, true} {
		req, _ := http.NewRequest("GET", "https://api.test/v1?key="+ph, nil)
		req.Header.Set("Authorization", "Bearer "+ph)
		res, err := client(h2).Do(req)
		if err != nil {
			t.Fatalf("h2=%v: %v", h2, err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		got := <-seen
		if got.Header.Get("Authorization") != "Bearer "+secret || got.URL.Query().Get("key") != secret {
			t.Errorf("h2=%v: upstream got %q %q", h2, got.Header.Get("Authorization"), got.URL.RawQuery)
		}
		if got.Host != "api.test" || string(body) != "hi api.test" {
			t.Errorf("h2=%v: host %q body %q", h2, got.Host, body)
		}
		if e := res.Header.Get("X-Echo"); strings.Contains(e, secret) {
			t.Errorf("h2=%v: the secret came back: %q", h2, e)
		}
	}

	// Git sends the token as a Basic password.
	req, _ := http.NewRequest("GET", "https://x.git.test/repo", nil)
	req.SetBasicAuth("x-access-token", ph)
	if res, err := client(false).Do(req); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
	}
	got := <-seen
	if u, pw, _ := got.BasicAuth(); u != "x-access-token" || pw != secret {
		t.Errorf("basic: %q %q", u, pw)
	}
	if got.Host != "x.git.test" {
		t.Errorf("basic host %q", got.Host)
	}

	// Another host gets a plain tunnel and the placeholder: the sandbox's
	// TLS goes to the server itself, which this test's sandbox does not
	// trust, so the request fails instead of reaching it with the secret.
	req, _ = http.NewRequest("GET", "https://other.test/", nil)
	req.Header.Set("Authorization", "Bearer "+ph)
	if _, err := client(false).Do(req); err == nil {
		t.Error("another host was intercepted")
	}

	// A forged Host header cannot send the secret elsewhere.
	req, _ = http.NewRequest("GET", "https://api.test/", nil)
	req.Host = "evil.test"
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("u:"+ph)))
	if res, err := client(false).Do(req); err == nil {
		res.Body.Close()
		if got := <-seen; got.Host != "api.test" {
			t.Errorf("forged host reached upstream as %q", got.Host)
		}
	}

	p.SetSecrets("sbx-1", nil)
	req, _ = http.NewRequest("GET", "https://api.test/", nil)
	if _, err := client(false).Do(req); err == nil {
		t.Error("intercepted after the secrets were forgotten")
	}
}
