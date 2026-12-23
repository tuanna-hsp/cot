package preview

import (
	"bytes"
	_ "embed" // the page's script
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

const (
	own        = "/__cot/"
	scriptPath = own + "preview.js"
	portPath   = own + "port/"
)

//go:embed preview.js
var script string

// Config is how one listener serves previews.
type Config struct {
	// Hosts are the accepted host names, without ports.
	Hosts []string
	// WebPort is the port of Cot's own page on this listener's host ("": the
	// scheme's default). Only that page may frame an app.
	WebPort string
}

// route is where a request goes in the sandbox.
type route struct {
	port int
	path string // escaped
	base string // the prefix that the browser sees, "" for the app itself
}

func (l *lease) route(u *url.URL) (route, bool) {
	p := u.EscapedPath()
	rest, ok := strings.CutPrefix(p, portPath)
	if !ok {
		return route{port: l.target, path: p}, !strings.HasPrefix(p, own)
	}
	num, path, _ := strings.Cut(rest, "/")
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || n > 65535 {
		return route{}, false
	}
	return route{port: n, path: "/" + path, base: portPath + num}, true
}

// Handler serves the app that has the port.
func (p *Pool) Handler(port int, cfg Config) http.Handler {
	ps := strconv.Itoa(port)
	allowed := map[string]bool{}
	for _, h := range cfg.Hosts {
		allowed[strings.ToLower(h)+":"+ps] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// As in package web: against DNS rebinding and other web sites, among
		// them the other previews, which are the same site to a browser.
		if !allowed[strings.ToLower(r.Host)] {
			http.Error(w, "unknown host "+r.Host, http.StatusMisdirectedRequest)
			return
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin := scheme + "://" + r.Host
		if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, origin) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "none", "same-origin":
		default:
			// Links into the app work, such as the way back from a sign-in.
			if r.Method != http.MethodGet || r.Header.Get("Sec-Fetch-Mode") != "navigate" {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}
		cot := scheme + "://" + strings.TrimSuffix(r.Host, ":"+ps)
		if cfg.WebPort != "" {
			cot += ":" + cfg.WebPort
		}
		if auth.DevBuild() {
			cot += " http://localhost:5173" // make web-dev
		}
		frame := "frame-ancestors 'self' " + cot

		u, err := p.Resolve(r)
		if err != nil {
			fail(w, r, frame, http.StatusUnauthorized, "Cot does not know you here.", err.Error(), false)
			return
		}
		l, leave := p.enter(port)
		if l == nil || l.owner != u.ID {
			if leave != nil {
				leave()
			}
			fail(w, r, frame, http.StatusNotFound, "No app is shown here.", "Open the preview in Cot again.", false)
			return
		}
		defer leave()
		done, err := p.Backend.UsePreview(r.Context(), u, l.session)
		if err != nil {
			p.failed(w, r, frame, l.target, err)
			return
		}
		defer done()
		if r.URL.Path == scriptPath {
			p.script(w, l)
			return
		}
		to, ok := l.route(r.URL)
		if !ok {
			http.NotFound(w, r)
			return
		}
		rp := &httputil.ReverseProxy{
			Transport:     l.transport,
			FlushInterval: -1, // apps stream
			Rewrite:       func(pr *httputil.ProxyRequest) { l.request(pr, to, origin) },
			ModifyResponse: func(res *http.Response) error {
				return l.response(res, r, to, origin, frame, ps)
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) { p.failed(w, r, frame, to.port, err) },
		}
		rp.ServeHTTP(w, r)
	})
}

// request makes a request look like one to localhost in the sandbox.
func (l *lease) request(pr *httputil.ProxyRequest, to route, origin string) {
	out := pr.Out
	out.URL.Scheme = "http"
	out.URL.Host = fmt.Sprintf("port-%d", to.port) // for the transport's dial
	out.URL.RawPath = to.path
	if p, err := url.PathUnescape(to.path); err == nil {
		out.URL.Path = p
	}
	// As it came: ReverseProxy drops parameters that Go cannot parse.
	out.URL.RawQuery = pr.In.URL.RawQuery
	out.Host = fmt.Sprintf("localhost:%d", to.port)
	app := fmt.Sprintf("http://localhost:%d", l.target)
	if out.Header.Get("Origin") != "" {
		out.Header.Set("Origin", app)
	}
	if ref, ok := strings.CutPrefix(out.Header.Get("Referer"), origin); ok {
		out.Header.Set("Referer", app+ref)
	} else {
		out.Header.Del("Referer")
	}
	out.Header.Del("Cookie")
	if c := l.ownCookies(pr.In.Header.Values("Cookie")); c != "" {
		out.Header.Set("Cookie", c)
	}
	if isPage(pr.In) {
		// The transport then asks for gzip and unpacks it, for the script.
		out.Header.Del("Accept-Encoding")
	}
}

// isPage reports whether the browser asks for a document to show.
func isPage(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "iframe", "frame":
		return true
	case "":
		return strings.Contains(r.Header.Get("Accept"), "text/html")
	}
	return false
}

var nonce = regexp.MustCompile(`'nonce-([A-Za-z0-9+/_=-]+)'`)

func (l *lease) response(res *http.Response, r *http.Request, to route, origin, frame, port string) error {
	h := res.Header
	if loc := h.Get("Location"); loc != "" {
		h.Set("Location", l.location(loc, to))
	}
	cookies := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, c := range cookies {
		h.Add("Set-Cookie", l.browserCookie(c, to.base, strings.HasPrefix(origin, "https:")))
	}
	// These would act on the whole host, and so on Cot and other previews.
	h.Del("Strict-Transport-Security")
	h.Del("Alt-Svc")
	if c := h.Get("Clear-Site-Data"); strings.Contains(c, "cookies") || strings.Contains(c, "*") {
		h.Del("Clear-Site-Data")
	}
	if res.StatusCode == http.StatusSwitchingProtocols {
		return nil
	}
	l.forgetOthers(h, r, port)

	// Cot's page may frame the app, whatever the app says; others may not.
	h.Del("X-Frame-Options")
	csp := h.Values("Content-Security-Policy")
	h.Del("Content-Security-Policy")
	var once string
	for _, c := range csp {
		if m := nonce.FindStringSubmatch(c); m != nil {
			once = m[1]
		}
		var keep []string
		for _, d := range strings.Split(c, ";") {
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(d)), "frame-ancestors") {
				keep = append(keep, d)
			}
		}
		if c = strings.Join(keep, ";"); strings.TrimSpace(c) != "" {
			h.Add("Content-Security-Policy", c)
		}
	}
	h.Add("Content-Security-Policy", frame)

	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if mt != "text/html" || !isPage(r) || r.Method == http.MethodHead || h.Get("Content-Encoding") != "" || res.StatusCode == http.StatusNoContent || res.StatusCode == http.StatusNotModified {
		return nil
	}
	tag := `<script src="` + scriptPath + `"`
	if once != "" {
		tag += ` nonce="` + once + `"`
	}
	res.Body = &inserter{body: res.Body, tag: []byte(tag + "></script>")}
	res.ContentLength = -1
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	return nil
}

// location rewrites a redirect of the app so that it stays in the preview.
func (l *lease) location(loc string, to route) string {
	u, err := url.Parse(loc)
	if err != nil {
		return loc
	}
	base := to.base
	if u.Host != "" {
		if (u.Scheme != "http" && u.Scheme != "") || !local(u.Hostname()) {
			return loc
		}
		n := 80
		if u.Port() != "" {
			n, _ = strconv.Atoi(u.Port())
		}
		if base = ""; n != l.target {
			base = portPath + strconv.Itoa(n)
		}
		u.Scheme, u.Host = "", ""
		if u.Path == "" {
			u.Path = "/"
		}
	} else if !strings.HasPrefix(u.Path, "/") {
		return loc // relative to where the browser is
	}
	s := u.String()
	if base == "" && strings.HasPrefix(s, "//") {
		return loc
	}
	return base + s
}

func local(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return strings.EqualFold(host, "localhost")
}

func (p *Pool) script(w http.ResponseWriter, l *lease) {
	cfg, _ := json.Marshal(map[string]any{"prefix": l.prefix(), "target": l.target, "ports": portPath})
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, strings.Replace(script, "__CONFIG__", string(cfg), 1))
}

// inserter puts tag into an HTML document as it streams: after the doctype,
// before anything else, so that it runs first. (Before the doctype it would
// put the page in quirks mode.) The script removes its element again.
type inserter struct {
	body io.ReadCloser
	tag  []byte
	buf  []byte // to return next
	done bool
	err  error
}

// maxProlog is how much is read in search of the end of the doctype.
const maxProlog = 16 << 10

func (i *inserter) Read(p []byte) (int, error) {
	for !i.done {
		chunk := make([]byte, 4096)
		n, err := i.body.Read(chunk)
		i.buf, i.err = append(i.buf, chunk[:n]...), err
		at, ok := afterDoctype(i.buf)
		if !ok && err == nil && len(i.buf) < maxProlog {
			continue
		}
		if !ok {
			at = 0
		}
		i.buf = append(i.buf[:at:at], append(bytes.Clone(i.tag), i.buf[at:]...)...)
		i.done = true
	}
	if len(i.buf) > 0 {
		n := copy(p, i.buf)
		i.buf = i.buf[n:]
		return n, nil
	}
	if i.err != nil {
		return 0, i.err
	}
	return i.body.Read(p)
}

func (i *inserter) Close() error { return i.body.Close() }

// afterDoctype finds where the document starts, past a byte order mark,
// comments and the doctype. It is not ok if b ends before that is clear.
func afterDoctype(b []byte) (int, bool) {
	const bom = "\xef\xbb\xbf"
	at := 0
	if bytes.HasPrefix(b, []byte(bom)) {
		at = len(bom)
	} else if strings.HasPrefix(bom, string(b)) {
		return 0, false
	}
	start := at
	for {
		rest := bytes.TrimLeft(b[at:], " \t\r\n\f")
		at = len(b) - len(rest)
		const doctype, comment = "<!doctype", "<!--"
		head := strings.ToLower(string(rest[:min(len(rest), len(doctype))]))
		switch {
		case strings.HasPrefix(head, comment):
			end := bytes.Index(rest[len(comment):], []byte("-->"))
			if end < 0 {
				return 0, false
			}
			at += len(comment) + end + 3
		case head == doctype:
			end := bytes.IndexByte(rest, '>')
			if end < 0 {
				return 0, false
			}
			return at + end + 1, true
		case strings.HasPrefix(doctype, head) || strings.HasPrefix(comment, head):
			return 0, false // more to come
		default:
			return start, true // no doctype
		}
	}
}

// failed answers a request that did not reach the app.
func (p *Pool) failed(w http.ResponseWriter, r *http.Request, frame string, port int, err error) {
	switch {
	case r.Context().Err() != nil:
		// The browser left.
	case errors.Is(err, service.ErrNoAnswer):
		fail(w, r, frame, http.StatusBadGateway, fmt.Sprintf("Nothing answers on port %d yet.", port),
			"Start the app in the terminal, or ask the agent to. It shows here as soon as it runs.", true)
	case errors.Is(err, service.ErrPaused):
		fail(w, r, frame, http.StatusServiceUnavailable, "This session is paused.", "Open its preview in Cot to continue.", false)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, runner.ErrNotFound):
		fail(w, r, frame, http.StatusNotFound, "No app is shown here.", "Its session was deleted.", false)
	default:
		p.Log.Warn("preview", "port", port, "err", err)
		msg := strings.TrimPrefix(err.Error(), service.ErrInvalid.Error()+": ")
		fail(w, r, frame, http.StatusBadGateway, fmt.Sprintf("The app on port %d did not answer.", port), msg, false)
	}
}

// The page is not part of Cot's UI, which it cannot load anything from, so it
// follows the system's theme.
var failPage = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Preview</title>{{if .Retry}}<meta http-equiv="refresh" content="2">{{end}}
<style>:root{color-scheme:light dark}body{font:15px/1.5 system-ui,sans-serif;max-width:32rem;margin:0;padding:1.5rem}span{opacity:.65}</style></head>
<body><p>{{.Title}} <span>{{.Text}}</span></p></body></html>
`))

func fail(w http.ResponseWriter, r *http.Request, frame string, status int, title, text string, retry bool) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; "+frame)
	if !isPage(r) {
		http.Error(w, title+" "+text, status)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = failPage.Execute(w, map[string]any{"Title": title, "Text": text, "Retry": retry && r.Method == http.MethodGet})
}
