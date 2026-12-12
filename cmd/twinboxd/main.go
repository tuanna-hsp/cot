// Command twinboxd is the Twinbox control plane with an embedded local Incus
// runner. In Milestone 1 it serves the API on a local Unix socket; callers are
// identified by their kernel-verified uid. tsnet (remote access) comes next.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sugetek/twinbox/internal/api"
	"github.com/sugetek/twinbox/internal/audit"
	"github.com/sugetek/twinbox/internal/auth"
	"github.com/sugetek/twinbox/internal/client"
	"github.com/sugetek/twinbox/internal/driver/incus"
	"github.com/sugetek/twinbox/internal/github"
	"github.com/sugetek/twinbox/internal/harness"
	"github.com/sugetek/twinbox/internal/runner"
	"github.com/sugetek/twinbox/internal/service"
	"github.com/sugetek/twinbox/internal/store"
	"github.com/sugetek/twinbox/internal/web"
)

func main() {
	var (
		socket      = flag.String("socket", client.DefaultSocket, "API Unix socket")
		dataDir     = flag.String("data-dir", "/var/lib/twinbox", "state directory (database, vault)")
		pool        = flag.String("pool", "default", "Incus storage pool (btrfs or zfs)")
		tplNet      = flag.String("template-network", "incusbr0", "bridge for Templates")
		sbxBridge   = flag.String("sandbox-bridge", "twbxbr0", "dedicated bridge for Sandboxes (created)")
		sbxCIDR     = flag.String("sandbox-cidr", "10.78.0.1/24", "gateway address of the sandbox bridge")
		agentBin    = flag.String("agent-binary", "/usr/lib/twinbox/twinbox-agent", "static twinbox-agent binary installed into Templates")
		trust       = flag.String("trust-bundle", "", "PEM CA bundle installed into Templates (TLS-intercepting proxies)")
		mirror      = flag.String("registry-mirror", "https://mirror.gcr.io", "Docker registry mirror configured in Templates (empty: none)")
		imageServer = flag.String("image-server", "https://images.linuxcontainers.org", "simplestreams image server for Template base images")
		bootstrap   = flag.String("bootstrap-admin", "", "create this admin on first start, as <id>:<unix uid>")
		maxRunning  = flag.Int("max-running", 4, "default running-sandbox cap per user")
		cpu         = flag.String("default-cpu", "2", "default sandbox CPU limit")
		mem         = flag.String("default-memory", "4GiB", "default sandbox memory limit")
		disk        = flag.String("default-disk", "20GiB", "default sandbox disk quota")
		headroom    = flag.Float64("min-free", 0.15, "refuse clones when the pool's free fraction is below this")
		denyExtra   = flag.String("deny-cidrs", "", "extra comma-separated CIDRs sandboxes may not reach")
		idle        = flag.Duration("idle-timeout", 30*time.Minute, "pause a session's sandbox after this long without activity (0: never)")
		webListen   = flag.String("web-listen", "127.0.0.1:7780", "loopback address for the web UI (empty: disabled); reach it remotely with ssh -L")
		webHosts    = flag.String("web-host", "", "extra comma-separated Host values the web UI accepts (e.g. devbox:7780)")
	)
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, config{
		socket: *socket, dataDir: *dataDir, bootstrap: *bootstrap,
		webListen: *webListen, webHosts: splitList(*webHosts),
		driver: incus.Config{
			Pool: *pool, TemplateNetwork: *tplNet, SandboxBridge: *sbxBridge, SandboxCIDR: *sbxCIDR,
			VaultRoot: filepath.Join(*dataDir, "auth"), AgentBinary: *agentBin, TrustBundle: *trust,
			RegistryMirror: *mirror, ImageServer: *imageServer, MinFreeFraction: *headroom,
			ExtraDenyCIDRs: splitList(*denyExtra),
		},
		defaults: service.Defaults{Limits: runner.Limits{CPU: *cpu, Memory: *mem, DiskSize: *disk}, MaxRunning: *maxRunning, IdleTimeout: *idle},
	}); err != nil {
		log.Error("twinboxd failed", "err", err)
		os.Exit(1)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type config struct {
	socket, dataDir, bootstrap string
	webListen                  string
	webHosts                   []string
	driver                     incus.Config
	defaults                   service.Defaults
}

func run(log *slog.Logger, cfg config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.dataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.dataDir, "twinbox.db"))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	drv, err := incus.New(cfg.driver)
	if err != nil {
		return err
	}
	rep, err := drv.Preflight(ctx)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	log.Info("preflight", "incus", rep.ServerVersion, "storage", rep.StorageDriver, "firewall", rep.Firewall, "idmapped_mounts", rep.IdmappedMounts)
	for _, w := range rep.Warnings {
		log.Warn("preflight", "warning", w)
	}
	if err := drv.EnsureNetworkPolicy(ctx); err != nil {
		return fmt.Errorf("network policy: %w", err)
	}

	svc := &service.Service{
		Store: st, Runner: drv, RunnerID: "local", Harnesses: harness.Builtin(),
		Audit: &audit.Log{Store: st, Log: log}, Defaults: cfg.defaults, Log: log,
		// Overridden only by the end-to-end tests.
		GitHub: github.Client{BaseURL: os.Getenv("TWINBOX_GITHUB_API")},
	}
	if err := svc.RegisterRunner(ctx); err != nil {
		return fmt.Errorf("register runner: %w", err)
	}
	if cfg.bootstrap != "" {
		id, uidStr, ok := strings.Cut(cfg.bootstrap, ":")
		uid, err := strconv.Atoi(uidStr)
		if !ok || err != nil {
			return errors.New("--bootstrap-admin must be <id>:<unix uid>")
		}
		if err := svc.Bootstrap(ctx, id, uid); err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		}
	}
	if err := svc.Reconcile(ctx); err != nil {
		log.Warn("reconcile failed", "err", err)
	}

	// Refresh the host-address deny list periodically (addresses can change).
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

	// Pause idle sessions.
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				svc.PauseIdle(ctx)
			}
		}
	}()

	// The socket directory must be traversable by every local user (the agent
	// socket directory below it stays 0700).
	if err := os.MkdirAll(filepath.Dir(cfg.socket), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(cfg.socket), 0o755); err != nil {
		return err
	}
	_ = os.Remove(cfg.socket)
	ln, err := net.Listen("unix", cfg.socket)
	if err != nil {
		return err
	}
	// Any local user may connect; identity comes from SO_PEERCRED and
	// unmapped uids are rejected.
	if err := os.Chmod(cfg.socket, 0o666); err != nil {
		return err
	}
	apiHandler := (&api.Server{Svc: svc, Log: log}).Handler()
	srv := &http.Server{
		Handler:           apiHandler,
		ConnContext:       auth.ConnContext,
		ReadHeaderTimeout: 10 * time.Second,
	}
	var webSrv *http.Server
	if cfg.webListen != "" {
		host, _, err := net.SplitHostPort(cfg.webListen)
		if err != nil {
			return fmt.Errorf("--web-listen: %w", err)
		}
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			// Identity is derived from the local socket owner: only loopback
			// connections can be attributed to a user.
			return fmt.Errorf("--web-listen must be a loopback address, got %s", cfg.webListen)
		}
		wl, err := net.Listen("tcp", cfg.webListen)
		if err != nil {
			return err
		}
		webSrv = &http.Server{
			Handler:           web.Handler(web.Config{API: apiHandler, Hosts: cfg.webHosts, Port: web.PortOf(wl.Addr().String())}),
			ConnContext:       auth.TCPConnContext,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			if err := webSrv.Serve(wl); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("web listener", "err", err)
			}
		}()
		log.Info("web UI listening", "url", "http://"+wl.Addr().String())
	}
	go func() {
		<-ctx.Done()
		svc.Shutdown()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if webSrv != nil {
			_ = webSrv.Shutdown(sctx)
		}
		_ = srv.Shutdown(sctx)
	}()
	log.Info("twinboxd listening", "socket", cfg.socket)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
