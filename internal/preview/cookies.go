package preview

import (
	"fmt"
	"net/http"
	"path"
	"strings"
)

// prefix starts the names of a session's cookies in the browser.
func (l *lease) prefix() string { return "cot_" + l.key + "_" }

// ownCookies returns the Cookie header for the app: the session's cookies
// under the app's names, and nobody else's.
func (l *lease) ownCookies(headers []string) string {
	var out []string
	for _, h := range headers {
		for _, c := range strings.Split(h, ";") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(c), l.prefix()); ok {
				out = append(out, name)
			}
		}
	}
	return strings.Join(out, "; ")
}

// browserCookie rewrites a Set-Cookie header of the app. It works on the text,
// because net/http drops what it does not know. base is the path under which
// the browser sees the app's paths, and secure says that it uses HTTPS.
func (l *lease) browserCookie(h, base string, secure bool) string {
	parts := strings.Split(h, ";")
	out := []string{l.prefix() + strings.TrimSpace(parts[0])}
	for _, a := range parts[1:] {
		a = strings.TrimSpace(a)
		k, v, _ := strings.Cut(a, "=")
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "domain":
			continue // the app thinks it is at localhost
		case "secure", "partitioned":
			// Not every browser takes these from http://localhost.
			if !secure {
				continue
			}
		case "samesite":
			// None needs Secure. Lax does here: the preview and the page
			// around it are the same site.
			if !secure && strings.EqualFold(strings.TrimSpace(v), "none") {
				a = "SameSite=Lax"
			}
		case "path":
			if v = strings.TrimSpace(v); base != "" && v != "/" && strings.HasPrefix(v, "/") {
				a = "Path=" + path.Join(base, v)
			}
		}
		out = append(out, a)
	}
	return strings.Join(out, "; ")
}

// Browsers keep localStorage and the like by port. When a port shows another
// app than the last time, the browser has to forget what the last one stored.
// A cookie per port remembers which app that was in this browser.
func (l *lease) forgetOthers(h http.Header, r *http.Request, port string) {
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "", "document", "iframe", "serviceworker":
	default:
		return // the page that asks may have stored something by now
	}
	name, app := "cot_preview_"+port, fmt.Sprintf("%s-%d", l.key, l.target)
	if c, err := r.Cookie(name); err == nil && c.Value == app {
		return
	}
	h.Set("Clear-Site-Data", `"storage"`)
	h.Add("Set-Cookie", (&http.Cookie{Name: name, Value: app, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600}).String())
}
