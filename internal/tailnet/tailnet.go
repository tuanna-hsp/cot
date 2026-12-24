// Package tailnet serves cotd inside a Tailscale network.
//
// cotd joins the tailnet as a device of its own (tsnet). Tailscale says who
// owns the device behind each request, and that login is the caller's
// identity. Nothing listens on the host's own interfaces.
package tailnet

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob"
	"tailscale.com/tsnet"

	"github.com/tuanna-hsp/cot/internal/auth"
)

// Config configures the device in the tailnet.
type Config struct {
	Hostname string // the device's name, such as "cot"
	Dir      string // state, with the device's key
	Log      *slog.Logger
	// Handler serves requests for the given Host values.
	Handler func(hosts []string) http.Handler

	// Preview serves a session's web app on a port of its own, for each of
	// PreviewPorts.
	PreviewPorts []int
	Preview      func(port int, hosts []string) http.Handler

	// For tests.
	controlURL string
	cert       func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	ready      func(*tsnet.Server)
	// OnUp is called once the node is up, with its URL and a way to dial
	// other nodes through it.
	OnUp func(url string, dial func(ctx context.Context, network, addr string) (net.Conn, error))
	// Funnel, if set, is served to the internet through Tailscale Funnel on
	// port 8443, and OnFunnel gets its URL.
	Funnel   http.Handler
	OnFunnel func(url string)
}

// FunnelPort is where Funnel serves. Not 443, which the tailnet uses.
const FunnelPort = "8443"

// Serve joins the tailnet and serves until ctx ends. The first time, it logs a
// link where an admin of the tailnet adds the device.
func Serve(ctx context.Context, cfg Config) error {
	// Keep Tailscale's client from sending its logs to Tailscale.
	envknob.SetNoLogsNoSupport()
	ts := &tsnet.Server{
		Hostname: cfg.Hostname, Dir: cfg.Dir, ControlURL: cfg.controlURL,
		UserLogf: func(f string, a ...any) { cfg.Log.Info("tailscale: " + fmt.Sprintf(f, a...)) },
	}
	defer ts.Close()
	st, err := ts.Up(ctx)
	if err != nil {
		return fmt.Errorf("join the tailnet: %w", err)
	}
	lc, err := ts.LocalClient()
	if err != nil {
		return err
	}
	// What browsers may call it: cot, cot.<tailnet>.ts.net and its addresses.
	name := strings.ToLower(strings.TrimSuffix(st.Self.DNSName, "."))
	short, _, _ := strings.Cut(name, ".")
	hosts := []string{short, name}
	for _, ip := range st.TailscaleIPs {
		if ip.Is6() {
			hosts = append(hosts, "["+ip.String()+"]")
		} else {
			hosts = append(hosts, ip.String())
		}
	}
	handler := identify(lc.WhoIs, isOwnAddr, cfg.Handler(hosts))

	cert := cfg.cert
	if cert == nil && len(st.CertDomains) > 0 {
		cert = lc.GetCertificate
	}
	errs := make(chan error, 2)
	var servers []*http.Server
	serve := func(addr string, h http.Handler, run func(*http.Server, net.Listener) error) error {
		ln, err := ts.Listen("tcp", addr)
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
		servers = append(servers, srv)
		go func() { errs <- run(srv, ln) }()
		return nil
	}
	plain := handler
	if cert != nil {
		plain = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		})
		if err := serve(":443", handler, func(s *http.Server, ln net.Listener) error {
			s.TLSConfig = &tls.Config{GetCertificate: cert, MinVersion: tls.VersionTLS12}
			return s.ServeTLS(ln, "", "")
		}); err != nil {
			return err
		}
		cfg.Log.Info("serving the tailnet", "url", "https://"+name)
	} else {
		// WireGuard encrypts it, but browsers do not treat it as secure.
		cfg.Log.Info("serving the tailnet without HTTPS; turn on MagicDNS and HTTPS certificates in the Tailscale admin console and restart cotd to use it", "url", "http://"+name)
	}
	if err := serve(":80", plain, (*http.Server).Serve); err != nil {
		return err
	}
	for _, port := range cfg.PreviewPorts {
		h := identify(lc.WhoIs, isOwnAddr, cfg.Preview(port, hosts))
		if err := serve(fmt.Sprintf(":%d", port), h, func(s *http.Server, ln net.Listener) error {
			if cert == nil {
				return s.Serve(ln)
			}
			s.TLSConfig = &tls.Config{GetCertificate: cert, MinVersion: tls.VersionTLS12}
			return s.ServeTLS(ln, "", "")
		}); err != nil {
			return err
		}
	}
	if cfg.Funnel != nil {
		if cert == nil {
			cfg.Log.Error("Funnel needs HTTPS certificates; turn on MagicDNS and HTTPS certificates in the Tailscale admin console and restart cotd")
		} else if ln, err := ts.ListenFunnel("tcp", ":"+FunnelPort, tsnet.FunnelOnly()); err != nil {
			// The rest of Cot works without it.
			cfg.Log.Error("Funnel is not available; allow it for this device in the tailnet policy file (nodeAttrs with \"funnel\")", "err", err)
		} else {
			srv := &http.Server{Handler: cfg.Funnel, ReadHeaderTimeout: 10 * time.Second}
			servers = append(servers, srv)
			go func() { errs <- srv.Serve(ln) }()
			url := "https://" + name + ":" + FunnelPort
			cfg.Log.Info("serving hooks to the internet through Funnel", "url", url+"/hooks/")
			if cfg.OnFunnel != nil {
				cfg.OnFunnel(url)
			}
		}
	}
	if cfg.ready != nil {
		cfg.ready(ts)
	}
	if cfg.OnUp != nil {
		scheme := "http://"
		if cert != nil {
			scheme = "https://"
		}
		cfg.OnUp(scheme+name, ts.Dial)
	}
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, s := range servers {
			_ = s.Shutdown(sctx)
		}
		return nil
	case err := <-errs:
		return err
	}
}

type whoIs func(ctx context.Context, remoteAddr string) (*apitype.WhoIsResponse, error)

// identify attaches the caller's Tailscale login to each request, or the
// reason why there is none.
func identify(who whoIs, own func(netip.Addr) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, err := caller(r, who, own)
		next.ServeHTTP(w, r.WithContext(auth.WithTailnet(r.Context(), login, err)))
	})
}

func caller(r *http.Request, who whoIs, own func(netip.Addr) bool) (string, error) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "", errors.New("the request has no tailnet address")
	}
	// Every account on this host shares the host's own Tailscale device, so
	// its owner's login would stand for all of them.
	if own(ap.Addr().Unmap()) {
		return "", errors.New("this request comes from the machine that runs Cot, where Tailscale cannot tell users apart; use the local address there instead, usually http://localhost:7780")
	}
	res, err := who(r.Context(), r.RemoteAddr)
	if err != nil || res == nil || res.Node == nil || res.UserProfile == nil {
		return "", errors.New("Tailscale does not know who sent this request")
	}
	if res.Node.IsTagged() {
		return "", fmt.Errorf("the device %s is tagged, so it belongs to no user; use a device that is signed in to Tailscale as a person", res.Node.ComputedName)
	}
	return res.UserProfile.LoginName, nil
}

// isOwnAddr reports whether an address belongs to this host.
func isOwnAddr(ip netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if o, ok := netip.AddrFromSlice(n.IP); ok && o.Unmap() == ip {
				return true
			}
		}
	}
	return false
}
