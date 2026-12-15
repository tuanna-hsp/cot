package webauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/store"
	"github.com/tuanna-hsp/cot/internal/web"
)

// google stands in for Google's token endpoint. id is what the next ID
// token says; the nonce comes from the sign-in that is under way.
type google struct {
	srv   *httptest.Server
	nonce string
	id    map[string]any
}

func newGoogle(t *testing.T) *google {
	g := &google{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("code") != "good-code" || r.PostForm.Get("client_secret") != "shh" || r.PostForm.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		c := map[string]any{"iss": "https://accounts.google.com", "aud": "client-1", "exp": time.Now().Add(time.Hour).Unix(),
			"nonce": g.nonce, "email": "Alice@Example.com", "email_verified": true}
		for k, v := range g.id {
			c[k] = v
		}
		b, _ := json.Marshal(c)
		tok := "e30." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": tok})
	}))
	t.Cleanup(g.srv.Close)
	return g
}

type env struct {
	t  *testing.T
	st *store.Store
	h  http.Handler
	g  *google
}

func setup(t *testing.T, domain string) *env {
	st, err := store.Open(filepath.Join(t.TempDir(), "cot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	for _, u := range []*store.User{{ID: "alice", Role: store.RoleMember, SignInEmail: "alice@example.com"}, {ID: "bob", Role: store.RoleMember}} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	g := newGoogle(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := New(Config{PublicURL: "https://cot.example.com/", ClientID: "client-1", ClientSecret: "shh", Domain: domain,
		Store: st, Audit: &audit.Log{Store: st, Log: log}, Log: log, AuthURL: "https://google.test/auth", TokenURL: g.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := auth.Resolve(r, st)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(u.ID))
	})
	h := a.Identify(web.Handler(web.Config{API: api, Auth: a.Handler(), Hosts: []string{"cot.example.com"}}))
	return &env{t: t, st: st, h: h, g: g}
}

func (e *env) do(method, path string, body io.Reader, cookies []*http.Cookie, hdr map[string]string) *http.Response {
	r := httptest.NewRequest(method, "https://cot.example.com"+path, body)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w.Result()
}

func cookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// signIn goes through Google's sign-in; it returns the callback's answer.
func (e *env) signIn(query string, mod func(q url.Values)) *http.Response {
	e.t.Helper()
	res := e.do("GET", "/auth/google"+query, nil, nil, nil)
	if res.StatusCode != http.StatusFound {
		return res
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	q := loc.Query()
	if loc.Host != "google.test" || q.Get("redirect_uri") != "https://cot.example.com/auth/google/callback" || q.Get("code_challenge_method") != "S256" {
		e.t.Fatalf("redirect %s", loc)
	}
	e.g.nonce = q.Get("nonce")
	back := url.Values{"code": {"good-code"}, "state": {q.Get("state")}}
	if mod != nil {
		mod(back)
	}
	return e.do("GET", "/auth/google/callback?"+back.Encode(), nil, []*http.Cookie{cookie(res, stateCookie)}, map[string]string{"Sec-Fetch-Site": "cross-site"})
}

func (e *env) whoami(c *http.Cookie) (int, string) {
	var cs []*http.Cookie
	if c != nil {
		cs = append(cs, c)
	}
	res := e.do("GET", "/api/v1/whoami", nil, cs, nil)
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(b))
}

func TestSignIn(t *testing.T) {
	e := setup(t, "")
	if code, _ := e.whoami(nil); code != http.StatusUnauthorized {
		t.Fatalf("no cookie: %d", code)
	}
	res := e.signIn("", nil)
	c := cookie(res, SessionCookie)
	if res.StatusCode != http.StatusFound || c == nil || !c.Secure || !c.HttpOnly {
		t.Fatalf("sign-in: %d %+v", res.StatusCode, c)
	}
	if code, who := e.whoami(c); code != 200 || who != "alice" {
		t.Fatalf("whoami %d %s", code, who)
	}
	// No other identity counts here.
	r := httptest.NewRequest("GET", "https://cot.example.com/api/v1/whoami", nil)
	r.Header.Set(auth.DevUserHeader, "alice")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("a header stood in for the cookie: %d", w.Code)
	}
	if code, _ := e.whoami(&http.Cookie{Name: SessionCookie, Value: "guess"}); code != http.StatusUnauthorized {
		t.Fatal("a made-up cookie worked")
	}

	// Signing out ends the session.
	if res := e.do("POST", "/auth/signout", nil, []*http.Cookie{c}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("sign-out without the header: %d", res.StatusCode)
	}
	e.do("POST", "/auth/signout", nil, []*http.Cookie{c}, map[string]string{RequestHeader: "1"})
	if code, _ := e.whoami(c); code != http.StatusUnauthorized {
		t.Fatal("still signed in")
	}

	// A removed user's sessions end.
	c = cookie(e.signIn("", nil), SessionCookie)
	_ = e.st.DeleteUserWebSessions(context.Background(), "alice")
	if code, _ := e.whoami(c); code != http.StatusUnauthorized {
		t.Fatal("signed in after the sessions were deleted")
	}
}

func TestSignInRefused(t *testing.T) {
	e := setup(t, "")
	for what, c := range map[string]struct {
		id  map[string]any
		mod func(url.Values)
	}{
		"wrong state":    {nil, func(q url.Values) { q.Set("state", "x") }},
		"wrong code":     {nil, func(q url.Values) { q.Set("code", "x") }},
		"cancelled":      {nil, func(q url.Values) { q.Set("error", "access_denied") }},
		"other app":      {map[string]any{"aud": "client-2"}, nil},
		"other issuer":   {map[string]any{"iss": "https://evil.test"}, nil},
		"expired":        {map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}, nil},
		"replayed":       {map[string]any{"nonce": "old"}, nil},
		"unverified":     {map[string]any{"email_verified": false}, nil},
		"not a Cot user": {map[string]any{"email": "mallory@example.com"}, nil},
	} {
		e.g.id = c.id
		res := e.signIn("", c.mod)
		if cookie(res, SessionCookie) != nil || res.StatusCode < 400 {
			t.Errorf("%s: signed in (%d)", what, res.StatusCode)
		}
	}
	// Another domain, when one is required.
	e = setup(t, "example.com")
	e.g.id = map[string]any{"hd": "other.com"}
	if res := e.signIn("", nil); cookie(res, SessionCookie) != nil {
		t.Fatal("an account of another domain signed in")
	}
	e.g.id = map[string]any{"hd": "example.com"}
	if res := e.signIn("", nil); cookie(res, SessionCookie) == nil {
		t.Fatalf("an account of the domain did not sign in: %d", res.StatusCode)
	}
}

func TestDesktopHandoff(t *testing.T) {
	e := setup(t, "")
	json1 := map[string]string{RequestHeader: "1", "Content-Type": "application/json"}
	if res := e.do("POST", "/auth/handoff", nil, nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("started without the header: %d", res.StatusCode)
	}
	res := e.do("POST", "/auth/handoff", nil, nil, json1)
	var h Handoff
	if err := json.NewDecoder(res.Body).Decode(&h); err != nil || h.ID == "" || len(h.Code) != 9 || !strings.HasPrefix(h.URL, "https://cot.example.com/auth/google?handoff=") {
		t.Fatalf("%+v %v", h, err)
	}
	poll := func(secret string) *http.Response {
		b, _ := json.Marshal(map[string]string{"id": h.ID, "secret": secret})
		return e.do("POST", "/auth/handoff/poll", strings.NewReader(string(b)), nil, json1)
	}
	if res := poll(h.Secret); res.StatusCode != http.StatusAccepted {
		t.Fatalf("before sign-in: %d", res.StatusCode)
	}
	if res := poll("guess"); res.StatusCode != http.StatusGone {
		t.Fatalf("wrong secret: %d", res.StatusCode)
	}

	// The browser signs in and is asked about the code; it gets no session.
	res = e.signIn("?handoff="+h.ID, nil)
	page, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || cookie(res, SessionCookie) != nil || !strings.Contains(string(page), h.Code) {
		t.Fatalf("confirm page %d: %s", res.StatusCode, page)
	}
	confirm := regexp.MustCompile(`name="confirm" value="([^"]+)"`).FindStringSubmatch(string(page))[1]
	form := func(token, origin string) *http.Response {
		return e.do("POST", "/auth/handoff/confirm", strings.NewReader(url.Values{"id": {h.ID}, "confirm": {token}}.Encode()), nil,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": origin})
	}
	if res := form(confirm, "https://evil.test"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("confirmed from another site: %d", res.StatusCode)
	}
	if res := form("guess", "https://cot.example.com"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("confirmed with a made-up token: %d", res.StatusCode)
	}
	if res := poll(h.Secret); res.StatusCode != http.StatusAccepted {
		t.Fatalf("before confirming: %d", res.StatusCode)
	}
	if res := form(confirm, "https://cot.example.com"); res.StatusCode != 200 {
		t.Fatalf("confirm: %d", res.StatusCode)
	}
	// The app's next poll signs it in, once.
	res = poll(h.Secret)
	c := cookie(res, SessionCookie)
	if res.StatusCode != 200 || c == nil {
		t.Fatalf("poll after confirming: %d", res.StatusCode)
	}
	if code, who := e.whoami(c); code != 200 || who != "alice" {
		t.Fatalf("whoami %d %s", code, who)
	}
	if res := poll(h.Secret); res.StatusCode != http.StatusGone {
		t.Fatalf("polled twice: %d", res.StatusCode)
	}
	// A link to a used or made-up handoff goes nowhere.
	if res := e.do("GET", "/auth/google?handoff="+h.ID, nil, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("used handoff: %d", res.StatusCode)
	}
}
