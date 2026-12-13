// Package egress limits where a sandbox may connect (FR-4.5).
//
// A restricted sandbox has no network card. Its only way out is an HTTP
// proxy on its own loopback, which an Incus proxy device forwards to a Unix
// socket on the runner host. The proxy serves one sandbox per socket, so it
// knows which sandbox asks without trusting anything the sandbox says, and
// connects only to allowed hosts whose addresses are not the host's own,
// the tailnet's or another sandbox's.
package egress

import (
	"fmt"
	"net"
	"slices"
	"strings"
)

// Port is the proxy's loopback port inside a restricted sandbox.
const Port = 3128

// Policy is a sandbox's egress. The zero value is open: the sandbox has a
// network card and reaches the internet directly, outside the proxy.
type Policy struct {
	Restricted bool `json:"restricted,omitempty"`
	// Allow lists hosts: "example.com" is that host only, "*.example.com"
	// any host under it.
	Allow []string `json:"allow,omitempty"`
}

// Allows reports whether a restricted sandbox may connect to host.
func (p Policy) Allows(host string) bool {
	if !p.Restricted {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, a := range p.Allow {
		if rest, ok := strings.CutPrefix(a, "*."); ok {
			if strings.HasSuffix(host, "."+rest) {
				return true
			}
		} else if host == a {
			return true
		}
	}
	return false
}

// Env is what processes in a sandbox need to find the proxy, which every
// sandbox uses: it holds back secrets, and in a restricted one it is the
// only way out.
// Most tools read the lower-case names, some only the upper-case ones.
func (p Policy) Env() map[string]string {
	url := fmt.Sprintf("http://127.0.0.1:%d", Port)
	no := "localhost,127.0.0.1,::1"
	return map[string]string{
		"http_proxy": url, "https_proxy": url, "HTTP_PROXY": url, "HTTPS_PROXY": url,
		"no_proxy": no, "NO_PROXY": no,
		// Node and Bun do not read the system's certificates.
		"NODE_EXTRA_CA_CERTS": CertPath,
	}
}

// With returns a copy of p that also allows hosts.
func (p Policy) With(hosts ...string) Policy {
	out := Policy{Restricted: p.Restricted, Allow: slices.Clone(p.Allow)}
	for _, h := range hosts {
		if !slices.Contains(out.Allow, h) {
			out.Allow = append(out.Allow, h)
		}
	}
	return out
}

// MaxHosts bounds an allowlist.
const MaxHosts = 200

// Normalize checks and cleans an allowlist that a person typed: one host or
// "*.domain" per entry, no schemes, paths or ports.
func Normalize(list []string) ([]string, error) {
	var out []string
	for _, raw := range list {
		h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if h == "" || slices.Contains(out, h) {
			continue
		}
		if err := checkPattern(h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if len(out) > MaxHosts {
		return nil, fmt.Errorf("the allowlist has %d hosts; at most %d are allowed", len(out), MaxHosts)
	}
	slices.Sort(out)
	return out, nil
}

func checkPattern(h string) error {
	name := strings.TrimPrefix(h, "*.")
	if strings.ContainsAny(name, "/:@ ") || strings.Contains(name, "*") {
		return fmt.Errorf("%q is not a host name: write a host such as github.com or *.github.com, without https:// or a path", h)
	}
	if net.ParseIP(name) != nil {
		return nil
	}
	labels := strings.Split(name, ".")
	if len(name) > 253 || (len(labels) < 2 && h != name) {
		return fmt.Errorf("%q is too broad: *. needs a domain such as *.example.com", h)
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return fmt.Errorf("%q is not a host name", h)
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return fmt.Errorf("%q is not a host name", h)
			}
		}
	}
	return nil
}
