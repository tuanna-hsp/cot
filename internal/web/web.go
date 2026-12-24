// Package web serves the browser UI and the API, on cotd's loopback TCP
// listener and in the tailnet.
//
// Identity comes from the kernel (auth.TCPConnContext) for local users and
// `ssh -L`, and from Tailscale (package tailnet) for the rest. The guards here
// stop other web sites from using a user's browser against it:
//
//   - Host must be a configured name (defeats DNS rebinding);
//   - state-changing API calls need the X-Cot-Request header, which a
//     cross-site page cannot send without a CORS preflight we never allow;
//   - when a browser sends Origin it must match the Host (covers WebSocket
//     and event streams, which carry no custom header).
package web

import (
	"embed"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/tuanna-hsp/cot/internal/auth"
)

//go:embed all:dist
var dist embed.FS

// RequestHeader must be present on state-changing API calls from browsers.
const RequestHeader = "X-Cot-Request"

// Config configures the web handler.
type Config struct {
	API http.Handler
	// Hosts are the accepted Host header values besides loopback names on
	// the listener's port (e.g. "devbox:7780" for an SSH tunnel alias).
	Hosts []string
	// Hooks serves /hooks/, if set.
	Hooks http.Handler
	// Auth serves /auth/ (Google sign-in), if set. Google's answer arrives
	// as a cross-site navigation, so it skips the cross-origin checks and
	// guards its own requests.
	Auth http.Handler
	// Port is the loopback listener's port. Empty: no loopback Host names.
	Port string
	// PreviewPorts lists the ports of this host that show the web apps of
	// sessions (package preview), if any. The UI may frame them.
	PreviewPorts func() []int
}

// Handler returns the guarded UI and API handler.
func Handler(cfg Config) http.Handler {
	allowed := map[string]bool{}
	if cfg.Port != "" {
		for _, h := range []string{"localhost", "127.0.0.1", "[::1]"} {
			allowed[h+":"+cfg.Port] = true
		}
	}
	for _, h := range cfg.Hosts {
		allowed[strings.ToLower(h)] = true
	}
	static := staticHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub and Slack post events here from their own hosts. The
		// requests carry no identity, so the browser checks below have
		// nothing to protect; their signatures are checked instead.
		if strings.HasPrefix(r.URL.Path, "/hooks/") && cfg.Hooks != nil {
			w.Header().Set("Cache-Control", "no-store")
			cfg.Hooks.ServeHTTP(w, r)
			return
		}
		host := strings.ToLower(r.Host)
		if !allowed[host] {
			http.Error(w, "unknown host "+r.Host+" (add it with cotd --web-host)", http.StatusMisdirectedRequest)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/auth/") && cfg.Auth != nil {
			cfg.Auth.ServeHTTP(w, r)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host && o != "https://"+r.Host {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		if sf := r.Header.Get("Sec-Fetch-Site"); sf == "cross-site" {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		// The apps in previews are the same site, on other ports.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "same-site" {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			switch r.Method {
			case http.MethodGet, http.MethodHead:
			default:
				if r.Header.Get(RequestHeader) == "" {
					http.Error(w, "missing "+RequestHeader+" header", http.StatusForbidden)
					return
				}
			}
			hd.Set("Cache-Control", "no-store")
			cfg.API.ServeHTTP(w, r)
			return
		}
		hd.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self' ws://"+r.Host+" wss://"+r.Host+"; frame-src "+frames(cfg, r)+"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		static.ServeHTTP(w, r)
	})
}

// frames lists what the UI may frame: the previews, on this host.
func frames(cfg Config, r *http.Request) string {
	var out []string
	if cfg.PreviewPorts != nil {
		scheme, host := "http://", r.Host
		if r.TLS != nil {
			scheme = "https://"
		}
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
			if strings.Contains(h, ":") {
				host = "[" + h + "]"
			}
		}
		for _, p := range cfg.PreviewPorts() {
			out = append(out, scheme+host+":"+strconv.Itoa(p))
		}
	}
	if len(out) == 0 {
		return "'none'"
	}
	return strings.Join(out, " ")
}

// UIConfig is served at /ui-config.json so the UI can adapt to the build.
func uiConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if auth.DevBuild() {
		_, _ = w.Write([]byte(`{"dev":true}`))
		return
	}
	_, _ = w.Write([]byte(`{"dev":false}`))
}

func staticHandler() http.Handler {
	sub, _ := fs.Sub(dist, "dist")
	files := http.FileServerFS(sub)
	_, err := fs.Stat(sub, "index.html")
	built := err == nil
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui-config.json" {
			uiConfig(w, r)
			return
		}
		if !built {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><title>Cot</title><p>The web UI is not built into this binary. Run <code>make web build</code>.</p>`))
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(sub, p); err != nil || strings.HasPrefix(path.Base(p), ".") {
			// Client-side route: serve the app shell.
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r2)
			return
		}
		if strings.HasSuffix(p, ".webmanifest") {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// PortOf returns the port of a listen address.
func PortOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	return p
}
