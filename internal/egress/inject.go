package egress

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
)

// A Secret is a value that a sandbox holds only as a placeholder. The proxy
// puts the value in place of the placeholder in the headers and query of
// HTTPS requests to Hosts, and nowhere else, so the value never enters the
// sandbox.
type Secret struct {
	Placeholder string   `json:"placeholder"`
	Value       string   `json:"value"`
	Hosts       []string `json:"hosts"` // as in an allowlist: example.com or *.example.com
}

// Placeholder makes the stand-in for value. It keeps a known prefix of the
// value, such as sk-ant-oat01- or ghp_, so that programs that check the form of a
// key accept it, and is the same for the same key and value, so that it
// survives restarts. key must be secret.
func Placeholder(key []byte, label, value string) string {
	prefix := ""
	for _, p := range keyPrefixes {
		if strings.HasPrefix(value, p) && len(p) > len(prefix) {
			prefix = p
		}
	}
	// As long as the value, where that leaves room for enough randomness.
	n := max(len(value)-len(prefix), 32)
	tail := "cotph"
	for i := byte(0); len(tail) < n; i++ {
		m := hmac.New(sha256.New, key)
		m.Write([]byte{i})
		m.Write([]byte(label))
		m.Write([]byte{0})
		m.Write([]byte(value))
		tail += hex.EncodeToString(m.Sum(nil))
	}
	return prefix + tail[:n]
}

// keyPrefixes are the public prefixes of known keys. Only these are kept:
// the rest of a key, separators included, is secret.
var keyPrefixes = []string{
	"sk-ant-oat01-", "sk-ant-api03-", "sk-ant-", "sk-proj-", "sk-svcacct-", "sk-admin-", "sk-",
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xoxb-", "xoxp-", "AIza",
}

// Matches reports whether host is one of the patterns.
func Matches(patterns []string, host string) bool {
	return Policy{Restricted: true, Allow: patterns}.Allows(host)
}

// forHost returns the secrets that go to host.
func forHost(secrets []Secret, host string) []Secret {
	var out []Secret
	for _, s := range secrets {
		if s.Placeholder != "" && s.Value != "" && Matches(s.Hosts, host) {
			out = append(out, s)
		}
	}
	return out
}

// inject puts the secrets in r's headers and query.
func inject(r *http.Request, secrets []Secret) {
	if len(secrets) == 0 {
		return
	}
	swap := func(v string) string {
		for _, s := range secrets {
			v = strings.ReplaceAll(v, s.Placeholder, s.Value)
		}
		return v
	}
	for k, vs := range r.Header {
		for i, v := range vs {
			// Git and others send a token as the password of Basic auth.
			if scheme, enc, ok := strings.Cut(v, " "); ok && strings.EqualFold(scheme, "basic") {
				if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc)); err == nil {
					if s := swap(string(dec)); s != string(dec) {
						vs[i] = scheme + " " + base64.StdEncoding.EncodeToString([]byte(s))
						continue
					}
				}
			}
			vs[i] = swap(v)
		}
		r.Header[k] = vs
	}
	if q := r.URL.RawQuery; q != "" {
		r.URL.RawQuery = swap(q)
	}
	if u := r.URL.User; u != nil {
		if p, ok := u.Password(); ok {
			r.URL.User = url.UserPassword(swap(u.Username()), swap(p))
		}
	}
}

// scrub takes the values out of response headers, in case a server repeats
// what it got.
func scrub(h http.Header, secrets []Secret) {
	for k, vs := range h {
		for i, v := range vs {
			for _, s := range secrets {
				v = strings.ReplaceAll(v, s.Value, s.Placeholder)
			}
			vs[i] = v
		}
		h[k] = vs
	}
}
