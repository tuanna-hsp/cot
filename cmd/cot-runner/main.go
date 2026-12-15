// Command cot-runner runs sandboxes for a cotd on another machine
// (Milestone 5). It joins once with a token that an admin made. Then it
// connects out to cotd and serves the runner API through that connection, or,
// with --listen, serves it on its Tailscale address, where only that cotd may
// call it.
//
//	cot-runner join --server https://cot.example.com --token TOKEN
//	cot-runner serve
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/tuanna-hsp/cot/internal/driver/incus"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/web"
)

const usage = `cot-runner: run sandboxes for a cotd on another machine

  cot-runner join --server URL --token TOKEN [--listen ADDR] join once (an admin makes the token under Runners);
                                                            without --listen, the runner connects out to cotd
  cot-runner serve [flags]                                   serve cotd (the cot-runner service runs this)
  cot-runner version

Flags of serve (as for cotd): --pool --environment-network --sandbox-bridge
--sandbox-cidr --agent-binary --trust-bundle --registry-mirror --image-server
--min-free --deny-cidrs --data-dir. Both take --config (default /etc/cot-runner/runner.json).
`

// version is set with -ldflags "-X main.version=..."
var version = "dev"

// config is what join keeps for serve.
type config struct {
	Server string `json:"server"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Listen string `json:"listen"`
	Secret string `json:"secret"`
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	var err error
	switch os.Args[1] {
	case "join":
		err = join(os.Args[2:])
	case "serve":
		err = serve(log, os.Args[2:])
	case "version", "--version":
		fmt.Println(version)
		return
	case "help", "-h", "--help":
		fmt.Print(usage)
		return
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cot-runner:", err)
		os.Exit(1)
	}
}

// checkListen accepts loopback and Tailscale addresses only: cotd's calls
// carry the secret in clear text, inside WireGuard.
func checkListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--listen %q: %w", addr, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("--listen needs an IP address: use this machine's Tailscale address (tailscale ip -4), such as %s:7790", "100.101.102.103")
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip) {
		return nil
	}
	return fmt.Errorf("--listen %s is not a Tailscale address; cot-runner serves only on the tailnet (tailscale ip -4)", host)
}

// checkServer accepts addresses where the runner's secret does not travel in
// clear text: https, or http inside the tailnet or on this machine.
func checkServer(server string) error {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return fmt.Errorf("--server %q is not an address such as https://cot.example.com", server)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		h := u.Hostname()
		if h == "localhost" || strings.HasSuffix(h, ".ts.net") || !strings.Contains(h, ".") {
			return nil
		}
		if ip, err := netip.ParseAddr(h); err == nil {
			ip = ip.Unmap()
			if ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip) {
				return nil
			}
		}
		return fmt.Errorf("--server %s is plain http on the internet, where the runner's secret could be read; use https", server)
	}
	return fmt.Errorf("--server %q must start with https://", server)
}

func join(args []string) error {
	fs := flag.NewFlagSet("join", flag.ContinueOnError)
	server := fs.String("server", "", "cotd's address, such as https://cot.example.ts.net")
	token := fs.String("token", "", "the join token from Runners → Add runner")
	listen := fs.String("listen", "", "serve cotd on this Tailscale address and port, such as 100.101.102.103:7790; empty: connect out to cotd instead")
	path := fs.String("config", "/etc/cot-runner/runner.json", "where to keep what joining gives")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *server == "" || *token == "" {
		return errors.New("usage: cot-runner join --server URL --token TOKEN [--listen ADDR]")
	}
	if *listen != "" {
		if err := checkListen(*listen); err != nil {
			return err
		}
	} else if err := checkServer(*server); err != nil {
		return err
	}
	body, _ := json.Marshal(service.JoinReq{Token: *token, Addr: *listen, Info: runner.Info{Driver: "incus", OS: runtime.GOOS, Arch: runtime.GOARCH}})
	url := strings.TrimSuffix(*server, "/") + "/api/v1/runners/join"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(web.RequestHeader, "1")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach cotd at %s: %w", *server, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("cotd answered %s", resp.Status)
	}
	var res service.JoinResult
	if err := json.Unmarshal(b, &res); err != nil {
		return err
	}
	cfg := config{Server: *server, ID: res.ID, Name: res.Name, Listen: *listen, Secret: res.Secret}
	if err := os.MkdirAll(filepath.Dir(*path), 0o700); err != nil {
		return err
	}
	out, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(*path, append(out, '\n'), 0o600); err != nil {
		return err
	}
	fmt.Printf("Joined as runner %s. Start it with: systemctl enable --now cot-runner\n", res.Name)
	return nil
}

func serve(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	path := fs.String("config", "/etc/cot-runner/runner.json", "what join kept")
	dataDir := fs.String("data-dir", "/var/lib/cot-runner", "state directory (the credential vault)")
	pool := fs.String("pool", "default", "Incus storage pool (btrfs or zfs)")
	envNet := fs.String("environment-network", "incusbr0", "bridge for Environments")
	sbxBridge := fs.String("sandbox-bridge", "twbxbr0", "dedicated bridge for Sandboxes (created)")
	sbxCIDR := fs.String("sandbox-cidr", "10.78.0.1/24", "gateway address of the sandbox bridge")
	agentBin := fs.String("agent-binary", "/usr/lib/cot/cot-agent", "static cot-agent binary installed into Environments")
	trust := fs.String("trust-bundle", "", "PEM CA bundle installed into Environments")
	mirror := fs.String("registry-mirror", "https://mirror.gcr.io", "Docker registry mirror configured in Environments (empty: none)")
	imageServer := fs.String("image-server", "https://images.linuxcontainers.org", "simplestreams image server")
	headroom := fs.Float64("min-free", 0.15, "refuse clones when the pool's free fraction is below this")
	denyExtra := fs.String("deny-cidrs", "", "extra comma-separated CIDRs sandboxes may not reach")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b, err := os.ReadFile(*path)
	if err != nil {
		return fmt.Errorf("%w: join first with cot-runner join", err)
	}
	var cfg config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return fmt.Errorf("%s: %w", *path, err)
	}
	if cfg.Listen != "" {
		if err := checkListen(cfg.Listen); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return err
	}
	var deny []string
	for _, p := range strings.Split(*denyExtra, ",") {
		if p = strings.TrimSpace(p); p != "" {
			deny = append(deny, p)
		}
	}
	drv, err := incus.New(incus.Config{
		Name: cfg.Name, Pool: *pool, EnvironmentNetwork: *envNet, SandboxBridge: *sbxBridge, SandboxCIDR: *sbxCIDR,
		VaultRoot: filepath.Join(*dataDir, "auth"), CADir: filepath.Join(*dataDir, "egress-ca"), AgentBinary: *agentBin, TrustBundle: *trust,
		RegistryMirror: *mirror, ImageServer: *imageServer, MinFreeFraction: *headroom, ExtraDenyCIDRs: deny,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := drv.Preflight(ctx)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	log.Info("preflight", "incus", rep.ServerVersion, "storage", rep.StorageDriver, "idmapped_mounts", rep.IdmappedMounts)
	for _, w := range rep.Warnings {
		log.Warn("preflight", "warning", w)
	}
	if err := drv.EnsureNetworkPolicy(ctx); err != nil {
		return fmt.Errorf("network policy: %w", err)
	}
	srv := &remote.Server{R: drv, Secret: cfg.Secret, Log: log, Harnesses: harness.Builtin()}
	drv.OnEgressDenied = func(ref, host string) { srv.Publish(remote.Event{Type: "egress_denied", Ref: ref, Host: host}) }
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := drv.EnsureNetworkPolicy(ctx); err != nil {
					log.Warn("network policy refresh failed", "err", err)
				}
			}
		}
	}()
	if cfg.Listen == "" {
		log.Info("runner connecting to cotd", "name", cfg.Name, "server", cfg.Server)
		return remote.ServeTunnel(ctx, cfg.Server, cfg.ID, cfg.Secret, srv.Handler(), log)
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("runner serving", "name", cfg.Name, "listen", cfg.Listen, "server", cfg.Server)
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
