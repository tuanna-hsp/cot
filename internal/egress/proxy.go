package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// Proxy serves the egress proxy of every restricted sandbox on a runner.
type Proxy struct {
	// Deny returns the networks that no sandbox may reach: the host's own
	// addresses, the tailnet and the sandbox bridges. Loopback, link-local,
	// multicast and unspecified addresses are always denied.
	Deny func() []netip.Prefix
	// Denied, if set, is told when a sandbox asks for a host that its
	// policy does not allow. It is called at most once per host every
	// deniedEvery for a sandbox.
	Denied func(ref, host string)
	// Resolve and Dial are for tests.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)

	mu   sync.Mutex
	refs map[string]*served
}

type served struct {
	ref    string
	ln     net.Listener
	srv    *http.Server
	mu     sync.Mutex
	pol    Policy
	denied map[string]time.Time
}

const deniedEvery = 10 * time.Minute

// Serve starts the proxy of sandbox ref on Unix socket sock, or changes the
// policy of one that is already served.
func (p *Proxy) Serve(ref, sock string, pol Policy) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refs == nil {
		p.refs = map[string]*served{}
	}
	if s, ok := p.refs[ref]; ok {
		s.mu.Lock()
		s.pol = pol
		s.mu.Unlock()
		if _, err := os.Stat(sock); err == nil {
			return nil
		}
		// The socket file went (a reboot emptied /run): listen again.
		_ = s.srv.Close()
		delete(p.refs, ref)
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return err
	}
	s := &served{ref: ref, ln: ln, pol: pol, denied: map[string]time.Time{}}
	s.srv = &http.Server{Handler: p.handler(s), ReadHeaderTimeout: 30 * time.Second}
	p.refs[ref] = s
	go func() { _ = s.srv.Serve(ln) }()
	return nil
}

// Stop ends the proxy of sandbox ref and its open connections.
func (p *Proxy) Stop(ref string) {
	p.mu.Lock()
	s, ok := p.refs[ref]
	delete(p.refs, ref)
	p.mu.Unlock()
	if ok {
		_ = s.srv.Close()
	}
}

func (s *served) policy() Policy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pol
}

// errDenied is a host the policy allows whose addresses are all off limits.
var errDenied = errors.New("its address belongs to this host, the tailnet or another sandbox")

func (p *Proxy) handler(s *served) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = r.In.URL
			r.Out.Host = r.In.Host
			r.Out.Header.Del("Proxy-Authorization")
		},
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           p.dial,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          16,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 5 * time.Minute,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.refuse(w, r.URL.Hostname(), err)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.URL.Hostname()
		if r.Method == http.MethodConnect {
			host, _, _ = net.SplitHostPort(r.Host)
		} else if !r.URL.IsAbs() {
			http.Error(w, "Cot egress proxy: send requests for absolute URLs or CONNECT", http.StatusBadRequest)
			return
		}
		if !s.policy().Allows(host) {
			p.denied(s, host)
			http.Error(w, fmt.Sprintf("Cot blocked %s: it is not in the egress allowlist of this session's environment. "+
				"A maintainer can add it on the Environments page.\n", host), http.StatusForbidden)
			return
		}
		if r.Method == http.MethodConnect {
			p.tunnel(w, r)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

func (p *Proxy) refuse(w http.ResponseWriter, host string, err error) {
	if errors.Is(err, errDenied) {
		http.Error(w, fmt.Sprintf("Cot blocked %s: %v.\n", host, err), http.StatusForbidden)
		return
	}
	http.Error(w, fmt.Sprintf("Cot could not reach %s: %v\n", host, err), http.StatusBadGateway)
}

func (p *Proxy) denied(s *served, host string) {
	if p.Denied == nil {
		return
	}
	s.mu.Lock()
	last, seen := s.denied[host]
	now := time.Now()
	if !seen || now.Sub(last) > deniedEvery {
		s.denied[host] = now
		s.mu.Unlock()
		p.Denied(s.ref, host)
		return
	}
	s.mu.Unlock()
}

func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	up, err := p.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		p.refuse(w, r.URL.Hostname(), err)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "Cot egress proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	_, _ = down.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	// Bytes the client sent after its CONNECT request.
	if n := buf.Reader.Buffered(); n > 0 {
		b, _ := buf.Reader.Peek(n)
		_, _ = up.Write(b)
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, down); closeWrite(up); done <- struct{}{} }()
	go func() { _, _ = io.Copy(down, up); closeWrite(down); done <- struct{}{} }()
	<-done
	<-done
	up.Close()
	down.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// dial connects to addr only through addresses that are not off limits. It
// resolves the name itself, so that a name cannot point at the host after
// the check.
func (p *Proxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		resolve := p.Resolve
		if resolve == nil {
			resolve = func(ctx context.Context, h string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
			}
		}
		if ips, err = resolve(ctx, host); err != nil {
			return nil, fmt.Errorf("look up %s: %w", host, err)
		}
	}
	var deny []netip.Prefix
	if p.Deny != nil {
		deny = p.Deny()
	}
	dial := p.Dial
	if dial == nil {
		d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		dial = d.DialContext
	}
	var last error = errDenied
	for _, ip := range ips {
		if offLimits(ip.Unmap(), deny) {
			continue
		}
		c, err := dial(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

func offLimits(ip netip.Addr, deny []netip.Prefix) bool {
	if !ip.IsValid() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range deny {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ParsePrefixes turns addresses and CIDRs into prefixes; bad ones are
// skipped.
func ParsePrefixes(list []string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range list {
		if !strings.Contains(s, "/") {
			if ip, err := netip.ParseAddr(s); err == nil {
				out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			}
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out
}
