package tailnet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"

	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/store"
)

func person(login string) *apitype.WhoIsResponse {
	return &apitype.WhoIsResponse{Node: &tailcfg.Node{}, UserProfile: &tailcfg.UserProfile{LoginName: login}}
}

func TestCaller(t *testing.T) {
	tagged := person("tagged-devices")
	tagged.Node.Tags = []string{"tag:server"}
	own := func(ip netip.Addr) bool { return ip == netip.MustParseAddr("100.64.0.9") }
	for _, c := range []struct {
		name, remote string
		res          *apitype.WhoIsResponse
		err          error
		want, fail   string
	}{
		{"a person", "100.64.0.1:5", person("alice@example.com"), nil, "alice@example.com", ""},
		{"a tagged device", "100.64.0.1:5", tagged, nil, "", "is tagged"},
		{"unknown to Tailscale", "100.64.0.1:5", nil, errors.New("no match"), "", "does not know"},
		{"this host", "100.64.0.9:5", person("owner@example.com"), nil, "", "localhost:7780"},
		{"this host, mapped", "[::ffff:100.64.0.9]:5", person("owner@example.com"), nil, "", "localhost:7780"},
		{"no address", "@", person("alice@example.com"), nil, "", "no tailnet address"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		got, err := caller(r, func(context.Context, string) (*apitype.WhoIsResponse, error) { return c.res, c.err }, own)
		if got != c.want || (c.fail == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.fail)) {
			t.Errorf("%s: got %q, %v", c.name, got, err)
		}
	}
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	env := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, env, env, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// A real tailnet inside the test: its control server, cotd's device and a
// user's device.
func TestServe(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a tailnet")
	}
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	control := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "tail-scale.ts.net",
		Logf:           logger.Discard,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "cot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	cert := selfSigned(t)
	ready, done := make(chan *tsnet.Server, 1), make(chan error, 1)
	var hosts []string
	sctx, stop := context.WithCancel(ctx)
	go func() {
		done <- Serve(sctx, Config{
			Hostname: "cot", Dir: t.TempDir(), Log: slog.New(slog.DiscardHandler), controlURL: control.HTTPTestServer.URL,
			cert:         func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
			ready:        func(s *tsnet.Server) { ready <- s },
			PreviewPorts: []int{7801},
			Preview: func(port int, h []string) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					u, err := auth.Resolve(r, st)
					if err != nil {
						http.Error(w, err.Error(), http.StatusUnauthorized)
						return
					}
					fmt.Fprintf(w, "preview %d of %s for %s", port, h[0], u.ID)
				})
			},
			Handler: func(h []string) http.Handler {
				hosts = h
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					u, err := auth.Resolve(r, st)
					if err != nil {
						http.Error(w, err.Error(), http.StatusUnauthorized)
						return
					}
					io.WriteString(w, "hello "+u.ID)
				})
			},
		})
	}()
	var cot *tsnet.Server
	select {
	case cot = <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	if len(hosts) < 3 || hosts[0] != "cot" || hosts[1] != "cot.tail-scale.ts.net" {
		t.Fatalf("hosts %q", hosts)
	}

	laptop := &tsnet.Server{Hostname: "laptop", Dir: t.TempDir(), Store: new(mem.Store), ControlURL: control.HTTPTestServer.URL, Ephemeral: true}
	t.Cleanup(func() { laptop.Close() })
	up, err := laptop.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	login := up.User[up.Self.UserID].LoginName
	ip, _ := cot.TailscaleIPs()
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true,
			// The test's network has no DNS.
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				_, port, _ := net.SplitHostPort(addr)
				return laptop.Dial(ctx, network, net.JoinHostPort(ip.String(), port))
			},
		},
	}
	get := func(url string) (int, string, string) {
		t.Helper()
		res, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Request.URL.String()
	}

	if code, body, _ := get("https://cot.tail-scale.ts.net/"); code != 401 || !strings.Contains(body, login) {
		t.Fatalf("a login nobody added: %d %q, want a 401 that names %q", code, body, login)
	}
	if err := st.CreateUser(ctx, &store.User{ID: "alice", Role: store.RoleMember, TailscaleLogin: strings.ToLower(login), MaxRunningSandboxes: 1}); err != nil {
		t.Fatal(err)
	}
	// Plain HTTP goes on to HTTPS.
	if code, body, url := get("http://cot/x?y=1"); code != 200 || body != "hello alice" || url != "https://cot.tail-scale.ts.net/x?y=1" {
		t.Fatalf("got %d %q at %s", code, body, url)
	}
	if code, body, _ := get("https://cot.tail-scale.ts.net:7801/"); code != 200 || body != "preview 7801 of cot for alice" {
		t.Fatalf("preview: %d %q", code, body)
	}

	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
