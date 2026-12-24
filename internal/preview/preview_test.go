package preview

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

// sandbox maps its ports to servers of the test.
type sandbox struct {
	ports map[int]string
	err   error
	uses  int
}

func (s *sandbox) UsePreview(_ context.Context, u *store.User, _ string) (func(), error) {
	if s.err != nil {
		return nil, s.err
	}
	s.uses++
	return func() { s.uses-- }, nil
}

func (s *sandbox) DialSession(ctx context.Context, u *store.User, id string, port int) (net.Conn, error) {
	if u.ID != "alice" || s.ports[port] == "" {
		return nil, service.ErrNoAnswer
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", s.ports[port])
}

type fixture struct {
	pool *Pool
	sb   *sandbox
	srv  *httptest.Server
	host string
	app  func(http.ResponseWriter, *http.Request)
	api  func(http.ResponseWriter, *http.Request)
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{sb: &sandbox{}}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.app(w, r) }))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.api(w, r) }))
	t.Cleanup(app.Close)
	t.Cleanup(api.Close)
	f.sb.ports = map[int]string{3000: app.Listener.Addr().String(), 8000: api.Listener.Addr().String()}
	f.pool = &Pool{Backend: f.sb, Log: slog.New(slog.DiscardHandler), Resolve: func(r *http.Request) (*store.User, error) {
		if u := r.Header.Get("Test-User"); u != "" {
			return &store.User{ID: u, Status: store.UserActive}, nil
		}
		return nil, auth.ErrUnauthenticated
	}}
	f.pool.Add(7801)
	if p, err := f.pool.Lease("alice", "s1", 3000); p != 7801 || err != nil {
		t.Fatal(p, err)
	}
	f.srv = httptest.NewServer(f.pool.Handler(7801, Config{Hosts: []string{"localhost"}, WebPort: "7780"}))
	t.Cleanup(f.srv.Close)
	return f
}

// do sends a request as alice's browser, on the preview's page.
func (f *fixture) do(t *testing.T, method, path string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	r, _ := http.NewRequest(method, f.srv.URL+path, nil)
	r.Host = "localhost:7801"
	r.Header.Set("Test-User", "alice")
	r.Header.Set("Accept-Encoding", "identity")
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
		}
		r.Header.Set(k, v)
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

var page = map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "same-site"}

func TestGuards(t *testing.T) {
	f := newFixture(t)
	f.app = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }
	for _, c := range []struct {
		name, method string
		hdr          map[string]string
		want         int
	}{
		{"the owner", "GET", nil, 200},
		{"another user", "GET", map[string]string{"Test-User": "bob"}, 404},
		{"nobody", "GET", map[string]string{"Test-User": ""}, 401},
		{"DNS rebinding", "GET", map[string]string{"Host": "evil.example:7801"}, 421},
		{"another port", "GET", map[string]string{"Host": "localhost:7802"}, 421},
		{"the app's own request", "POST", map[string]string{"Origin": "http://localhost:7801", "Sec-Fetch-Site": "same-origin"}, 200},
		{"Cot's frame", "GET", page, 200},
		{"a link from a site", "GET", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"}, 200},
		{"another preview's request", "POST", map[string]string{"Origin": "http://localhost:7802", "Sec-Fetch-Site": "same-site"}, 403},
		{"another preview's image", "GET", map[string]string{"Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "no-cors"}, 403},
		{"a form of another site", "POST", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"}, 403},
	} {
		if res, body := f.do(t, c.method, "/", c.hdr); res.StatusCode != c.want {
			t.Errorf("%s: %d %q, want %d", c.name, res.StatusCode, body, c.want)
		}
	}
	if f.sb.uses != 0 {
		t.Errorf("%d requests still count", f.sb.uses)
	}
}

func TestAppSeesLocalhost(t *testing.T) {
	f := newFixture(t)
	f.app = func(w http.ResponseWriter, r *http.Request) {
		for k, want := range map[string]string{"Origin": "http://localhost:3000", "Referer": "http://localhost:3000/a?b", "Cookie": "sid=1; theme=dark",
			"X-Forwarded-For": "", "X-Forwarded-Host": ""} {
			if got := strings.Join(r.Header.Values(k), "|"); got != want {
				t.Errorf("%s: %q, want %q", k, got, want)
			}
		}
		if r.Host != "localhost:3000" || r.RequestURI != "/x%2Fy/z?q=a;b&c=%zz" {
			t.Errorf("host %q, URI %q", r.Host, r.RequestURI)
		}
		w.Header().Set("Strict-Transport-Security", "max-age=1000")
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.Header().Add("Set-Cookie", "sid=2; Path=/; Domain=localhost; Secure; SameSite=None; HttpOnly")
		w.Header().Add("Set-Cookie", "odd name=a,b; Path=/app; Max-Age=5")
	}
	mine := (&lease{key: cookieKey("s1")}).prefix()
	res, _ := f.do(t, "POST", "/x%2Fy/z?q=a;b&c=%zz", map[string]string{
		"Origin": "http://localhost:7801", "Referer": "http://localhost:7801/a?b", "Sec-Fetch-Dest": "empty",
		"Cookie": mine + "sid=1; __Host-cot_session=secret; cot_00000000_sid=other; " + mine + "theme=dark; cot_preview_7801=x"})
	if got, want := res.Header.Values("Set-Cookie"), []string{mine + "sid=2; Path=/; SameSite=Lax; HttpOnly", mine + "odd name=a,b; Path=/app; Max-Age=5"}; !slices.Equal(got, want) {
		t.Errorf("cookies\n got %q\nwant %q", got, want)
	}
	if res.Header.Get("Strict-Transport-Security") != "" || res.Header.Get("Clear-Site-Data") != "" {
		t.Errorf("headers for the whole host: %v", res.Header)
	}
}

func TestSecondPort(t *testing.T) {
	f := newFixture(t)
	f.api = func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "localhost:8000" || r.URL.Path != "/users/1" || r.Header.Get("Origin") != "http://localhost:3000" {
			t.Errorf("%s %s from %s", r.Host, r.URL, r.Header.Get("Origin"))
		}
		w.Header().Add("Set-Cookie", "a=1; Path=/users")
		w.Header().Add("Set-Cookie", "b=1; Path=/")
		w.Header().Set("Location", "/login")
		w.WriteHeader(302)
	}
	res, _ := f.do(t, "GET", "/__cot/port/8000/users/1", map[string]string{"Origin": "http://localhost:7801", "Sec-Fetch-Dest": "empty"})
	p := (&lease{key: cookieKey("s1")}).prefix()
	if got := res.Header.Values("Set-Cookie"); !slices.Equal(got, []string{p + "a=1; Path=/__cot/port/8000/users", p + "b=1; Path=/"}) {
		t.Errorf("cookies %q", got)
	}
	if got := res.Header.Get("Location"); got != "/__cot/port/8000/login" {
		t.Errorf("location %q", got)
	}
	if res, _ := f.do(t, "GET", "/__cot/nothing", nil); res.StatusCode != 404 {
		t.Errorf("reserved path: %d", res.StatusCode)
	}
}

func TestLocation(t *testing.T) {
	l := &lease{target: 3000}
	for _, c := range [][2]string{
		{"/a?b#c", "/a?b#c"},
		{"next", "next"},
		{"http://localhost:3000/a", "/a"},
		{"http://127.0.0.1:3000", "/"},
		{"http://localhost:8000/login?x=1", "/__cot/port/8000/login?x=1"},
		{"https://accounts.example.com/o", "https://accounts.example.com/o"},
		{"//evil.example/x", "//evil.example/x"},
	} {
		if got := l.location(c[0], route{port: 3000}); got != c[1] {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
}

func TestPagesGetTheScript(t *testing.T) {
	f := newFixture(t)
	const tag = `<script src="/__cot/preview.js"`
	f.app = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "script-src 'nonce-abc123'; frame-ancestors 'none'")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			io.WriteString(w, "<!doctype html><p>plain")
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		io.WriteString(z, "<!doctype html><p>packed")
		z.Close()
	}
	res, body := f.do(t, "GET", "/", page)
	if body != "<!doctype html>"+tag+` nonce="abc123"></script><p>packed` {
		t.Errorf("body %q", body)
	}
	csp := res.Header.Values("Content-Security-Policy")
	if res.Header.Get("X-Frame-Options") != "" || len(csp) != 2 || strings.Contains(csp[0], "frame-ancestors") || !strings.HasPrefix(csp[1], "frame-ancestors 'self' http://localhost:7780") {
		t.Errorf("framing: %v", res.Header)
	}
	// The app's own requests get what the app sent.
	if _, body := f.do(t, "GET", "/", map[string]string{"Sec-Fetch-Dest": "empty"}); strings.Contains(body, tag) {
		t.Errorf("changed a fetch: %q", body)
	}
	if res, body := f.do(t, "GET", scriptPath, nil); res.StatusCode != 200 || !strings.Contains(body, `"target":3000`) || strings.Contains(body, "__CONFIG__") {
		t.Errorf("script: %d", res.StatusCode)
	}
}

func TestAfterDoctype(t *testing.T) {
	for _, c := range [][2]string{
		{"<!DOCTYPE html>\n<html>", "<!DOCTYPE html>|\n<html>"},
		{"\xef\xbb\xbf <!-- a > b --> <!doctype html><p>", "\xef\xbb\xbf <!-- a > b --> <!doctype html>|<p>"},
		{"<html><p>", "|<html><p>"},
		{"text", "|text"},
		{"", "|"},
	} {
		// One byte at a time, as a slow app might send it.
		i := &inserter{body: io.NopCloser(oneByte{strings.NewReader(c[0])}), tag: []byte("|")}
		if b, err := io.ReadAll(i); string(b) != c[1] || err != nil {
			t.Errorf("%q: %q %v", c[0], b, err)
		}
	}
}

type oneByte struct{ r io.Reader }

func (o oneByte) Read(p []byte) (int, error) { return o.r.Read(p[:1]) }

func TestBrowserForgetsTheLastApp(t *testing.T) {
	f := newFixture(t)
	f.app = func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }
	res, _ := f.do(t, "GET", "/", page)
	var mark string
	for _, c := range res.Cookies() {
		mark = c.Name + "=" + c.Value
	}
	if res.Header.Get("Clear-Site-Data") != `"storage"` || mark == "" {
		t.Fatalf("a new app: %v", res.Header)
	}
	with := map[string]string{"Cookie": mark}
	for k, v := range page {
		with[k] = v
	}
	if res, _ := f.do(t, "GET", "/", with); res.Header.Get("Clear-Site-Data") != "" {
		t.Error("the same app lost its storage")
	}
	f.pool.taken[7801].used = time.Now().Add(-time.Hour)
	if _, err := f.pool.Lease("alice", "s2", 3000); err != nil {
		t.Fatal(err)
	}
	if res, _ := f.do(t, "GET", "/", with); res.Header.Get("Clear-Site-Data") == "" {
		t.Error("another session's app sees the storage")
	}
}

func TestWebSocket(t *testing.T) {
	f := newFixture(t)
	f.app = func(w http.ResponseWriter, r *http.Request) {
		// Checks that Origin and Host match, as dev servers do.
		c, err := (&websocket.Upgrader{Subprotocols: []string{"vite-hmr"}}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, m, _ := c.ReadMessage()
		_ = c.WriteMessage(websocket.TextMessage, append([]byte("got "), m...))
	}
	c, _, err := (&websocket.Dialer{Subprotocols: []string{"vite-hmr"}}).Dial("ws"+strings.TrimPrefix(f.srv.URL, "http")+"/hmr",
		http.Header{"Host": {"localhost:7801"}, "Origin": {"http://localhost:7801"}, "Test-User": {"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.WriteMessage(websocket.TextMessage, []byte("hi"))
	if _, m, err := c.ReadMessage(); string(m) != "got hi" || err != nil || c.Subprotocol() != "vite-hmr" {
		t.Fatalf("%q %v", m, err)
	}
	f.pool.mu.Lock()
	defer f.pool.mu.Unlock()
	if f.pool.taken[7801].active != 1 {
		t.Error("an open WebSocket does not hold the port")
	}
}

func TestProblems(t *testing.T) {
	f := newFixture(t)
	f.sb.ports[3000] = ""
	if res, body := f.do(t, "GET", "/", page); res.StatusCode != 502 || !strings.Contains(body, "Nothing answers on port 3000") || !strings.Contains(body, "refresh") {
		t.Errorf("no app: %d %s", res.StatusCode, body)
	}
	for err, want := range map[error]int{service.ErrPaused: 503, store.ErrNotFound: 404, errors.New("boom"): 502} {
		f.sb.err = err
		if res, _ := f.do(t, "GET", "/", page); res.StatusCode != want {
			t.Errorf("%v: %d", err, res.StatusCode)
		}
	}
}

func TestLease(t *testing.T) {
	p := &Pool{}
	p.Add(1)
	p.Add(2)
	lease := func(session string, target int) int {
		n, err := p.Lease("alice", session, target)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	a, b := lease("a", 3000), lease("a", 8000)
	if a == b || lease("a", 3000) != a {
		t.Fatal("each app keeps one port")
	}
	if _, err := p.Lease("bob", "b", 3000); !errors.Is(err, ErrFull) {
		t.Fatalf("took a port that is in use: %v", err)
	}
	p.taken[a].used, p.taken[b].used = time.Now().Add(-2*time.Hour), time.Now().Add(-3*time.Hour)
	p.taken[b].active = 1 // an open WebSocket
	if n, err := p.Lease("bob", "b", 3000); n != a || err != nil {
		t.Fatalf("got %d, %v", n, err)
	}
}

func TestParsePorts(t *testing.T) {
	if got, err := ParsePorts("7801, 7805-7807,7805"); err != nil || !slices.Equal(got, []int{7801, 7805, 7806, 7807}) {
		t.Errorf("%v %v", got, err)
	}
	if got, err := ParsePorts(""); err != nil || got != nil {
		t.Errorf("%v %v", got, err)
	}
	for _, s := range []string{"x", "0", "5-2", "1-65535", "70000"} {
		if _, err := ParsePorts(s); err == nil {
			t.Errorf("%q is accepted", s)
		}
	}
}
