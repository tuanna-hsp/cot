// Package webauth signs people in with Google on cotd's public listener,
// which serves Cot outside the tailnet from behind a TLS proxy.
//
// There, nothing about the connection says who the caller is: only a
// session cookie does. Google's sign-in (OpenID Connect, code flow with
// PKCE) proves an email address, and the user whose signin_email it is gets
// a session. No one signs themselves up: an admin sets the email first.
//
// The desktop app cannot sign in inside its window, because Google refuses
// embedded web views. It starts a handoff instead: it shows a code and opens
// the system browser, the person signs in there and confirms the code, and
// the app, polling with a secret only it has, then gets its own session.
package webauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/store"
)

const (
	// SessionCookie holds the session token. __Host- keeps it to this host,
	// over https, for the whole site.
	SessionCookie = "__Host-cot_session"
	stateCookie   = "__Host-cot_signin"
	sessionTTL    = 30 * 24 * time.Hour
	handoffTTL    = 10 * time.Minute
	stateTTL      = 10 * time.Minute
	// RequestHeader must be on the JSON calls, as on the API.
	RequestHeader = "X-Cot-Request"
)

// Config configures Google sign-in.
type Config struct {
	// PublicURL is where people open Cot, such as https://cot.example.com.
	PublicURL    string
	ClientID     string
	ClientSecret string
	// Domain, if set, admits only Google Workspace accounts of this domain.
	Domain string
	Store  *store.Store
	Audit  *audit.Log
	Log    *slog.Logger

	// Google's endpoints; tests replace them.
	AuthURL, TokenURL string
	HTTP              *http.Client
}

// Auth is Google sign-in for one public URL.
type Auth struct {
	cfg    Config
	origin string
}

// New checks cfg and returns its sign-in.
func New(cfg Config) (*Auth, error) {
	u, err := url.Parse(strings.TrimSuffix(cfg.PublicURL, "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("the public URL must be https://host, such as https://cot.example.com, without a path; got %q", cfg.PublicURL)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("Google sign-in needs an OAuth client ID and secret")
	}
	if cfg.AuthURL == "" {
		cfg.AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = "https://oauth2.googleapis.com/token"
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	cfg.PublicURL = u.Scheme + "://" + u.Host
	return &Auth{cfg: cfg, origin: cfg.PublicURL}, nil
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func token() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Identify marks each request with the user of its session cookie, or with
// auth.ErrSignIn. auth.Resolve then trusts nothing else.
func (a *Auth) Identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := "", auth.ErrSignIn
		if c, cerr := r.Cookie(SessionCookie); cerr == nil && c.Value != "" {
			if uid, lerr := a.cfg.Store.WebSessionUser(r.Context(), hash(c.Value)); lerr == nil {
				id, err = uid, nil
			}
		}
		next.ServeHTTP(w, r.WithContext(auth.WithWebSession(r.Context(), id, err)))
	})
}

// Handler serves /auth/.
func (a *Auth) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /auth/google", a.start)
	m.HandleFunc("GET /auth/google/callback", a.callback)
	m.HandleFunc("POST /auth/handoff", a.json(a.handoffStart))
	m.HandleFunc("POST /auth/handoff/poll", a.json(a.handoffPoll))
	m.HandleFunc("POST /auth/handoff/confirm", a.handoffConfirm)
	m.HandleFunc("POST /auth/signout", a.json(a.signOut))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		// Not no-referrer: browsers then send "Origin: null" with the
		// confirming form, which handoffConfirm checks.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		m.ServeHTTP(w, r)
	})
}

// --- the browser sign-in ---

type signinState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Handoff  string `json:"h,omitempty"`
}

func (a *Auth) redirectURI() string { return a.origin + "/auth/google/callback" }

func (a *Auth) start(w http.ResponseWriter, r *http.Request) {
	st := signinState{State: token(), Nonce: token(), Verifier: token(), Handoff: r.URL.Query().Get("handoff")}
	if st.Handoff != "" {
		if _, err := a.cfg.Store.GetHandoff(r.Context(), st.Handoff); err != nil {
			a.page(w, http.StatusNotFound, "This sign-in has expired", "Start it again in the Cot app.", nil)
			return
		}
	}
	b, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: base64.RawURLEncoding.EncodeToString(b), Path: "/",
		MaxAge: int(stateTTL.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	challenge := sha256.Sum256([]byte(st.Verifier))
	q := url.Values{
		"client_id": {a.cfg.ClientID}, "redirect_uri": {a.redirectURI()}, "response_type": {"code"},
		"scope": {"openid email profile"}, "state": {st.State}, "nonce": {st.Nonce}, "prompt": {"select_account"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
	}
	if a.cfg.Domain != "" {
		q.Set("hd", a.cfg.Domain)
	}
	http.Redirect(w, r, a.cfg.AuthURL+"?"+q.Encode(), http.StatusFound)
}

// claims are what cotd reads of Google's ID token.
type claims struct {
	Iss           string          `json:"iss"`
	Aud           json.RawMessage `json:"aud"`
	Exp           int64           `json:"exp"`
	Nonce         string          `json:"nonce"`
	Email         string          `json:"email"`
	EmailVerified bool            `json:"email_verified"`
	HD            string          `json:"hd"`
}

func (c *claims) hasAudience(id string) bool {
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		return one == id
	}
	var many []string
	_ = json.Unmarshal(c.Aud, &many)
	for _, a := range many {
		if a == id {
			return true
		}
	}
	return false
}

// exchange trades the code for Google's ID token. The token comes straight
// from Google's token endpoint over TLS, which OpenID Connect accepts in
// place of checking its signature (Core 1.0, 3.1.3.7).
func (a *Auth) exchange(ctx context.Context, code, verifier string) (*claims, error) {
	form := url.Values{
		"code": {code}, "client_id": {a.cfg.ClientID}, "client_secret": {a.cfg.ClientSecret},
		"redirect_uri": {a.redirectURI()}, "grant_type": {"authorization_code"}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.cfg.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach Google: %w", err)
	}
	defer res.Body.Close()
	var out struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || res.StatusCode != http.StatusOK || out.IDToken == "" {
		return nil, fmt.Errorf("Google did not accept the sign-in (%d %s)", res.StatusCode, out.Error)
	}
	parts := strings.Split(out.IDToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("Google's answer is not an ID token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("Google's ID token cannot be read")
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("Google's ID token cannot be read")
	}
	return &c, nil
}

func (a *Auth) check(c *claims, nonce string) (string, error) {
	switch {
	case c.Iss != "https://accounts.google.com" && c.Iss != "accounts.google.com":
		return "", errors.New("the ID token is not from Google")
	case !c.hasAudience(a.cfg.ClientID):
		return "", errors.New("the ID token is for another app")
	case time.Unix(c.Exp, 0).Before(time.Now()):
		return "", errors.New("the ID token has expired")
	case subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1:
		return "", errors.New("the ID token is not for this sign-in")
	case c.Email == "" || !c.EmailVerified:
		return "", errors.New("Google has not verified this account's email address")
	case a.cfg.Domain != "" && !strings.EqualFold(c.HD, a.cfg.Domain):
		return "", fmt.Errorf("only accounts of %s may sign in", a.cfg.Domain)
	}
	return strings.ToLower(c.Email), nil
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var st signinState
	c, err := r.Cookie(stateCookie)
	if err == nil {
		var b []byte
		if b, err = base64.RawURLEncoding.DecodeString(c.Value); err == nil {
			err = json.Unmarshal(b, &st)
		}
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	q := r.URL.Query()
	if err != nil || st.State == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		a.page(w, http.StatusBadRequest, "Sign-in did not finish", "It took too long, or started in another browser. Try again.", signInLink)
		return
	}
	if e := q.Get("error"); e != "" {
		a.page(w, http.StatusUnauthorized, "Sign-in was cancelled", "Google said: "+e+".", signInLink)
		return
	}
	cl, err := a.exchange(ctx, q.Get("code"), st.Verifier)
	var email string
	if err == nil {
		email, err = a.check(cl, st.Nonce)
	}
	if err != nil {
		a.cfg.Log.Info("sign-in refused", "err", err)
		a.page(w, http.StatusUnauthorized, "Sign-in failed", err.Error()+".", signInLink)
		return
	}
	u, err := a.cfg.Store.UserBySignInEmail(ctx, email)
	if err != nil {
		a.cfg.Log.Info("sign-in by an unknown account", "email", email)
		a.page(w, http.StatusForbidden, "This account is not a Cot user",
			email+" may not sign in here. Ask an admin to add it: cot user set-email <user> "+email+", or Settings → Users.", signInLink)
		return
	}
	if st.Handoff != "" {
		a.handoffAsk(w, r, st.Handoff, u)
		return
	}
	if err := a.newSession(w, r, u.ID, false); err != nil {
		a.page(w, http.StatusInternalServerError, "Sign-in failed", err.Error(), signInLink)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (a *Auth) newSession(w http.ResponseWriter, r *http.Request, userID string, desktop bool) error {
	t := token()
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	if err := a.cfg.Store.AddWebSession(r.Context(), &store.WebSession{TokenHash: hash(t), UserID: userID,
		ExpiresAt: time.Now().Add(sessionTTL).UTC().Format(time.RFC3339), UserAgent: ua}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: t, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	a.cfg.Audit.Record(r.Context(), userID, "auth.signin", "user", userID, map[string]any{"method": "google", "desktop": desktop})
	return nil
}

func (a *Auth) signOut(w http.ResponseWriter, r *http.Request) (int, any) {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		if uid, err := a.cfg.Store.WebSessionUser(r.Context(), hash(c.Value)); err == nil {
			a.cfg.Audit.Record(r.Context(), uid, "auth.signout", "user", uid, nil)
		}
		_ = a.cfg.Store.DeleteWebSession(r.Context(), hash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	return http.StatusOK, map[string]bool{"ok": true}
}

// --- the desktop handoff ---

// codeChars leave out letters and digits that look alike.
const codeChars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func displayCode() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = codeChars[int(b[i])%len(codeChars)]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// Handoff is what the desktop app gets to start its sign-in.
type Handoff struct {
	ID     string `json:"id"`
	Code   string `json:"code"`   // shown in the app and the browser
	Secret string `json:"secret"` // kept by the app, for polling
	URL    string `json:"url"`    // opened in the system browser
}

func (a *Auth) handoffStart(w http.ResponseWriter, r *http.Request) (int, any) {
	h := Handoff{ID: ident.Random(16), Code: displayCode(), Secret: token()}
	h.URL = a.origin + "/auth/google?handoff=" + h.ID
	if err := a.cfg.Store.AddHandoff(r.Context(), &store.SignInHandoff{ID: h.ID, Code: h.Code, SecretHash: hash(h.Secret),
		ExpiresAt: time.Now().Add(handoffTTL).UTC().Format(time.RFC3339)}); err != nil {
		return http.StatusInternalServerError, map[string]string{"error": "Cot could not start the sign-in"}
	}
	return http.StatusOK, h
}

// handoffAsk shows the browser the app's code, to confirm that it is the
// app on the person's screen and not one of someone who sent them the link.
func (a *Auth) handoffAsk(w http.ResponseWriter, r *http.Request, id string, u *store.User) {
	h, err := a.cfg.Store.GetHandoff(r.Context(), id)
	if err != nil || h.UserID != "" {
		a.page(w, http.StatusNotFound, "This sign-in has expired", "Start it again in the Cot app.", nil)
		return
	}
	confirm := token()
	if err := a.cfg.Store.SetHandoffUser(r.Context(), id, u.ID, hash(confirm)); err != nil {
		a.page(w, http.StatusNotFound, "This sign-in has expired", "Start it again in the Cot app.", nil)
		return
	}
	a.page(w, http.StatusOK, "Sign in to the Cot app?",
		"Confirm only if the Cot app on your screen shows this code. If you did not start this sign-in, close this page.",
		&pageForm{Code: h.Code, ID: id, Confirm: confirm, User: cmpOr(u.DisplayName, u.ID)})
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *Auth) handoffConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != a.origin {
		a.page(w, http.StatusForbidden, "Sign-in refused", "The confirmation came from another site.", nil)
		return
	}
	if err := r.ParseForm(); err != nil {
		a.page(w, http.StatusBadRequest, "Sign-in failed", "The form cannot be read.", nil)
		return
	}
	id := r.PostForm.Get("id")
	h, err := a.cfg.Store.GetHandoff(r.Context(), id)
	if err != nil || h.UserID == "" || h.ConfirmHash == "" ||
		subtle.ConstantTimeCompare([]byte(hash(r.PostForm.Get("confirm"))), []byte(h.ConfirmHash)) != 1 {
		a.page(w, http.StatusNotFound, "This sign-in has expired", "Start it again in the Cot app.", nil)
		return
	}
	if err := a.cfg.Store.ConfirmHandoff(r.Context(), id); err != nil {
		a.page(w, http.StatusInternalServerError, "Sign-in failed", err.Error(), nil)
		return
	}
	a.page(w, http.StatusOK, "You are signed in", "Go back to the Cot app. You can close this page.", nil)
}

func (a *Auth) handoffPoll(w http.ResponseWriter, r *http.Request) (int, any) {
	var req struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		return http.StatusBadRequest, map[string]string{"error": "bad request"}
	}
	h, err := a.cfg.Store.GetHandoff(r.Context(), req.ID)
	if err != nil || subtle.ConstantTimeCompare([]byte(hash(req.Secret)), []byte(h.SecretHash)) != 1 {
		return http.StatusGone, map[string]string{"error": "This sign-in has expired; start it again."}
	}
	if !h.Confirmed {
		return http.StatusAccepted, map[string]bool{"pending": true}
	}
	_ = a.cfg.Store.DeleteHandoff(r.Context(), h.ID)
	if err := a.newSession(w, r, h.UserID, true); err != nil {
		return http.StatusInternalServerError, map[string]string{"error": err.Error()}
	}
	return http.StatusOK, map[string]bool{"ok": true}
}

// json wraps a JSON call, which, as on the API, needs RequestHeader: a
// form on another site cannot set it.
func (a *Auth) json(h func(http.ResponseWriter, *http.Request) (int, any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(RequestHeader) == "" {
			http.Error(w, "missing "+RequestHeader+" header", http.StatusForbidden)
			return
		}
		status, body := h(w, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
}

// --- pages ---

type pageForm struct {
	Code, ID, Confirm, User string
}

var signInLink = &pageForm{} // a page with a link to sign in again

var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} – Cot</title>
<style>
:root{color-scheme:light dark;font:16px/1.5 system-ui,sans-serif}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f8f8f6;color:#181d16}
main{max-width:26rem;padding:2rem}
h1{font-size:1.25rem;margin:0 0 .5rem}
p{margin:.5rem 0;color:#4b5048}
.code{font:600 1.75rem/1.2 ui-monospace,monospace;letter-spacing:.08em;margin:1.25rem 0}
button,a.btn{display:inline-block;border:0;border-radius:999px;padding:.5rem 1rem;font:inherit;background:#181d16;color:#fff;text-decoration:none;cursor:pointer}
@media (prefers-color-scheme:dark){body{background:#1f1e1d;color:#ececea}p{color:#9c9a92}button,a.btn{background:#ececea;color:#1f1e1d}}
</style></head><body><main>
<h1>{{.Title}}</h1><p>{{.Text}}</p>
{{with .Form}}{{if .ID}}<p>Signed in with Google as {{.User}}.</p>
<div class="code">{{.Code}}</div>
<form method="post" action="/auth/handoff/confirm"><input type="hidden" name="id" value="{{.ID}}"><input type="hidden" name="confirm" value="{{.Confirm}}"><button type="submit">Sign in to the app</button></form>
{{else}}<p><a class="btn" href="/auth/google">Sign in with Google</a></p>{{end}}{{end}}
</main></body></html>`))

func (a *Auth) page(w http.ResponseWriter, status int, title, text string, form *pageForm) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, map[string]any{"Title": title, "Text": text, "Form": form})
}
