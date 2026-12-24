// Command cotd is the Cot control plane with an embedded local Incus
// runner. It serves the API on a Unix socket and the web UI on loopback, where
// the kernel identifies callers, and in a tailnet, where Tailscale does.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tuanna-hsp/cot/internal/api"
	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/client"
	"github.com/tuanna-hsp/cot/internal/driver/incus"
	"github.com/tuanna-hsp/cot/internal/github"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/preview"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/hub"
	"github.com/tuanna-hsp/cot/internal/runner/pool"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
	"github.com/tuanna-hsp/cot/internal/tailnet"
	"github.com/tuanna-hsp/cot/internal/vault"
	"github.com/tuanna-hsp/cot/internal/web"
	"github.com/tuanna-hsp/cot/internal/webauth"
)

// version is set with -ldflags "-X main.version=..."
var version = "dev"

func main() {
	var (
		socket      = flag.String("socket", client.DefaultSocket, "API Unix socket")
		dataDir     = flag.String("data-dir", "/var/lib/cot", "state directory (database, vault)")
		pool        = flag.String("pool", "default", "Incus storage pool (btrfs or zfs)")
		envNet      = flag.String("environment-network", "incusbr0", "bridge for Environments")
		sbxBridge   = flag.String("sandbox-bridge", "twbxbr0", "dedicated bridge for Sandboxes (created)")
		sbxCIDR     = flag.String("sandbox-cidr", "10.78.0.1/24", "gateway address of the sandbox bridge")
		agentBin    = flag.String("agent-binary", "/usr/lib/cot/cot-agent", "static cot-agent binary installed into Environments")
		trust       = flag.String("trust-bundle", "", "PEM CA bundle installed into Environments (TLS-intercepting proxies)")
		mirror      = flag.String("registry-mirror", "https://mirror.gcr.io", "Docker registry mirror configured in Environments (empty: none)")
		imageServer = flag.String("image-server", "https://images.linuxcontainers.org", "simplestreams image server for the base image")
		testAgent   = flag.Bool("test-agent", false, "offer Echo, an agent without AI for tests")
		baseImage   = flag.String("base-image", service.DefaultBaseImage, "image on the image server that every environment is built from")
		bootstrap   = flag.String("bootstrap-admin", "", "create this admin on first start, as <id>:<unix uid>")
		maxRunning  = flag.Int("max-running", 10, "default running-sandbox cap per user")
		cpu         = flag.String("default-cpu", "2", "default sandbox CPU limit")
		mem         = flag.String("default-memory", "4GiB", "default sandbox memory limit")
		disk        = flag.String("default-disk", "20GiB", "default sandbox disk quota")
		headroom    = flag.Float64("min-free", 0.15, "refuse clones when the pool's free fraction is below this")
		denyExtra   = flag.String("deny-cidrs", "", "extra comma-separated CIDRs sandboxes may not reach")
		idle        = flag.Duration("idle-timeout", 30*time.Minute, "pause sessions and stop environments after this long without activity (0: never)")
		secretsKey  = flag.String("secrets-key", "/etc/cot/secrets.key", "file with the key that encrypts saved secrets (created on first start); back it up apart from the data directory")
		webListen   = flag.String("web-listen", "127.0.0.1:7780", "loopback address for the web UI (empty: disabled); reach it remotely with ssh -L")
		webHosts    = flag.String("web-host", "", "extra comma-separated Host values the web UI accepts (e.g. devbox:7780)")
		previews    = flag.String("preview-ports", "7801-7810", "ports that show the web apps of sessions, on the addresses of the web UI: loopback and the tailnet (empty: no previews); forward them too with ssh -L")
		tailscale   = flag.String("tailscale-hostname", "", "join your tailnet as a device with this name, such as cot, and serve the web UI there (empty: disabled)")
		funnel      = flag.Bool("tailscale-funnel", false, "serve /hooks/ (GitHub and Slack triggers of automations), and nothing else, to the internet through Tailscale Funnel on port 8443")
		noLocal     = flag.Bool("no-local-runner", false, "run no sandboxes on this machine, and need no Incus: environments go on remote runners, and this machine keeps only the users' logins, sealed with the secrets key (for a cotd in a cloud)")
		pubListen   = flag.String("public-listen", "", "address for a TLS proxy in front of cotd, such as 127.0.0.1:7781, serving Cot outside the tailnet with Google sign-in (needs --public-url and --google-client-id)")
		pubURL      = flag.String("public-url", "", "the https address people open, such as https://cot.example.com; the proxy must pass its Host")
		googleID    = flag.String("google-client-id", "", "OAuth client ID of a Google Cloud web application, for sign-in on --public-listen")
		googleKey   = flag.String("google-client-secret-file", "/etc/cot/google-client-secret", "file with that client's secret")
		googleHD    = flag.String("google-domain", "", "admit only Google Workspace accounts of this domain (still one Cot user each)")
		hooksURL    = flag.String("hooks-url", "", "public base URL whose /hooks/ a proxy forwards to the web listener, for GitHub and Slack triggers (instead of --tailscale-funnel)")
	)
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	previewPorts, err := preview.ParsePorts(*previews)
	if err != nil {
		log.Error("cotd failed", "err", fmt.Errorf("--preview-ports: %w", err))
		os.Exit(1)
	}
	if err := run(log, config{
		socket: *socket, dataDir: *dataDir, secretsKey: *secretsKey, bootstrap: *bootstrap,
		webListen: *webListen, webHosts: splitList(*webHosts), previewPorts: previewPorts, tailscale: *tailscale, funnel: *funnel, noLocal: *noLocal, testAgent: *testAgent, baseImage: *baseImage,
		publicListen: *pubListen, publicURL: strings.TrimSuffix(*pubURL, "/"), googleID: *googleID, googleSecretFile: *googleKey, googleDomain: *googleHD, hooksURL: strings.TrimSuffix(*hooksURL, "/"),
		driver: incus.Config{
			Pool: *pool, EnvironmentNetwork: *envNet, SandboxBridge: *sbxBridge, SandboxCIDR: *sbxCIDR,
			VaultRoot: filepath.Join(*dataDir, "auth"), CADir: filepath.Join(*dataDir, "egress-ca"), AgentBinary: *agentBin, TrustBundle: *trust,
			RegistryMirror: *mirror, ImageServer: *imageServer, MinFreeFraction: *headroom,
			ExtraDenyCIDRs: splitList(*denyExtra),
		},
		defaults: service.Defaults{Limits: runner.Limits{CPU: *cpu, Memory: *mem, DiskSize: *disk}, MaxRunning: *maxRunning, IdleTimeout: *idle},
	}); err != nil {
		log.Error("cotd failed", "err", err)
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
	secretsKey                 string
	webListen                  string
	tailscale                  string
	funnel                     bool
	noLocal                    bool
	testAgent                  bool
	baseImage                  string
	publicListen, publicURL    string
	googleID, googleSecretFile string
	googleDomain               string
	hooksURL                   string
	webHosts                   []string
	previewPorts               []int
	driver                     incus.Config
	defaults                   service.Defaults
}

// openSecrets loads the key for secrets. It does not replace a lost key while
// there are secrets that need it.
func openSecrets(ctx context.Context, st *store.Store, path string) (seal.Box, error) {
	n, err := st.CountSecrets(ctx)
	if err != nil {
		return seal.Box{}, err
	}
	box, err := seal.Open(path, n == 0)
	if errors.Is(err, fs.ErrNotExist) {
		return box, fmt.Errorf("the key %s is missing, but %d saved secrets need it; restore it from your backup and restart cotd", path, n)
	}
	return box, err
}

func run(log *slog.Logger, cfg config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.dataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.dataDir, "cot.db"))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	// The key is needed before the runner when the vault is sealed.
	box, boxErr := openSecrets(ctx, st, cfg.secretsKey)
	var local runner.Runner
	var drv *incus.Driver
	if cfg.noLocal {
		if boxErr != nil {
			return fmt.Errorf("--no-local-runner keeps logins sealed with the secrets key: %w", boxErr)
		}
		name, _ := os.Hostname()
		local = &hub.Runner{Name: name, Vault: vault.Vault{Root: cfg.driver.VaultRoot}, Box: box}
		log.Info("this machine runs no sandboxes; environments go on remote runners")
	} else {
		if drv, err = incus.New(cfg.driver); err != nil {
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
		local = drv
	}

	runners := &pool.Pool{Local: local, Log: log}
	harnesses := harness.Builtin()
	if !cfg.testAgent {
		delete(harnesses, harness.TestAgent)
	}
	svc := &service.Service{
		Store: st, Runner: runners, Pool: runners, RunnerID: pool.LocalID, Harnesses: harnesses,
		Audit: &audit.Log{Store: st, Log: log}, Defaults: cfg.defaults, Log: log, NoSandboxes: cfg.noLocal, BaseImage: cfg.baseImage, Version: version,
		// Overridden only by the end-to-end tests.
		GitHub: github.Client{BaseURL: os.Getenv("COT_GITHUB_API")},
	}
	runners.Locate = svc.LocateRef
	svc.Updater = selfUpdater(log)
	// cotd's tailnet node may be in this process only (tsnet), so runners
	// are dialed through it once it is up.
	var tsDial atomic.Pointer[remote.Dialer]
	var tsURL atomic.Pointer[string]
	svc.RunnerDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if d := tsDial.Load(); d != nil {
			if ap, err := netip.ParseAddrPort(addr); err == nil && !ap.Addr().IsLoopback() {
				return (*d)(ctx, network, addr)
			}
		}
		return (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
	}
	svc.PublicURL = func() string {
		if cfg.publicURL != "" {
			return cfg.publicURL
		}
		if u := tsURL.Load(); u != nil {
			return *u
		}
		return ""
	}
	var funnelURL atomic.Pointer[string]
	svc.HooksURL = func() string {
		if cfg.hooksURL != "" {
			return cfg.hooksURL
		}
		if u := funnelURL.Load(); u != nil {
			return *u
		}
		// The public listener serves /hooks/ too.
		if cfg.publicListen != "" {
			return cfg.publicURL
		}
		return ""
	}
	if drv != nil {
		drv.OnEgressDenied = svc.EgressDenied
	}
	if svc.Secrets = box; boxErr != nil {
		// Sessions still work, without the saved secrets.
		log.Error("secrets are not available", "err", boxErr)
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
	if err := svc.ConnectRunners(ctx); err != nil {
		log.Warn("remote runners", "err", err)
	}
	if err := svc.Reconcile(ctx); err != nil {
		log.Warn("reconcile failed", "err", err)
	}
	if err := svc.EnsureDefaultEnvironment(ctx); err != nil {
		return fmt.Errorf("default environment: %w", err)
	}
	// Runners keep secrets in memory only.
	svc.RestoreSecrets(ctx, "")
	// Ask the remote runners how they are.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				svc.CheckRunners(ctx)
			}
		}
	}()

	// Refresh the host-address deny list periodically (addresses can change).
	go func() {
		if drv == nil {
			return
		}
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

	// Pause idle sessions and environments.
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

	// Start the automations that are due, at the start of each minute.
	go func() {
		for {
			wait := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute + time.Second))
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
				svc.RunDueAutomations(ctx)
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
	previews := &preview.Pool{Backend: svc, Log: log, Resolve: func(r *http.Request) (*store.User, error) { return auth.Resolve(r, st) }}
	apiSrv := &api.Server{Svc: svc, Log: log}
	apiHandler, hooks := apiSrv.Handler(), apiSrv.HooksHandler()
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
			Handler:           web.Handler(web.Config{API: apiHandler, Hooks: hooks, Hosts: cfg.webHosts, Port: web.PortOf(wl.Addr().String()), PreviewPorts: previews.Ports}),
			ConnContext:       auth.TCPConnContext,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			if err := webSrv.Serve(wl); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("web listener", "err", err)
			}
		}()
		servePreviews(ctx, log, cfg, previews, host, web.PortOf(wl.Addr().String()))
		log.Info("web UI listening", "url", "http://"+wl.Addr().String())
	}
	if cfg.webListen == "" && cfg.tailscale != "" {
		for _, port := range cfg.previewPorts {
			previews.Add(port)
		}
	}
	if len(previews.Ports()) > 0 {
		svc.Previews = previews
	}
	if cfg.publicListen != "" {
		if err := servePublic(ctx, log, cfg, st, svc, apiHandler, hooks); err != nil {
			return err
		}
	}
	if cfg.funnel && cfg.tailscale == "" {
		return errors.New("--tailscale-funnel needs --tailscale-hostname")
	}
	if cfg.tailscale != "" {
		// On its own: without a network, or before an admin adds the device,
		// Cot still works on this machine.
		go func() {
			tc := tailnet.Config{
				Hostname: cfg.tailscale, Dir: filepath.Join(cfg.dataDir, "tailscale"), Log: log,
				Handler: func(hosts []string) http.Handler {
					return web.Handler(web.Config{API: apiHandler, Hooks: hooks, Hosts: append(hosts, cfg.webHosts...), PreviewPorts: previews.Ports})
				},
				PreviewPorts: previews.Ports(),
				Preview: func(port int, hosts []string) http.Handler {
					return previews.Handler(port, preview.Config{Hosts: hosts})
				},
				OnUp: func(url string, dial func(context.Context, string, string) (net.Conn, error)) {
					d := remote.Dialer(dial)
					tsDial.Store(&d)
					tsURL.Store(&url)
				},
			}
			if cfg.funnel {
				// Only the hooks: the UI and API stay inside the tailnet.
				tc.Funnel = hooks
				tc.OnFunnel = func(url string) { funnelURL.Store(&url) }
			}
			err := tailnet.Serve(ctx, tc)
			if err != nil && ctx.Err() == nil {
				log.Error("Cot is not reachable in the tailnet", "err", err)
			}
		}()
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
	log.Info("cotd listening", "socket", cfg.socket, "version", version)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// servePreviews serves sessions' web apps next to the loopback web UI, where
// the kernel identifies callers in the same way. A port that something else
// uses is left out.
func servePreviews(ctx context.Context, log *slog.Logger, cfg config, previews *preview.Pool, host, webPort string) {
	hosts := []string{"localhost", "127.0.0.1", "[::1]"}
	for _, h := range cfg.webHosts {
		if i := strings.LastIndex(h, ":"); i > strings.LastIndex(h, "]") {
			h = h[:i]
		}
		hosts = append(hosts, h)
	}
	for _, port := range cfg.previewPorts {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			log.Warn("a preview port is not available; choose others with --preview-ports", "port", port, "err", err)
			continue
		}
		previews.Add(port)
		srv := &http.Server{
			Handler:           previews.Handler(port, preview.Config{Hosts: hosts, WebPort: webPort}),
			ConnContext:       auth.TCPConnContext,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			<-ctx.Done()
			_ = srv.Close()
		}()
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("preview listener", "port", port, "err", err)
			}
		}()
	}
}

// servePublic serves Cot to a TLS proxy, for people outside the tailnet.
// Only a Google sign-in identifies callers there.
func servePublic(ctx context.Context, log *slog.Logger, cfg config, st *store.Store, svc *service.Service, apiHandler, hooks http.Handler) error {
	if cfg.publicURL == "" || cfg.googleID == "" {
		return errors.New("--public-listen needs --public-url and --google-client-id: outside the tailnet, people sign in with Google")
	}
	secret, err := os.ReadFile(cfg.googleSecretFile)
	if err != nil {
		return fmt.Errorf("the Google client secret: %w (put it in %s, readable by root only)", err, cfg.googleSecretFile)
	}
	signin, err := webauth.New(webauth.Config{
		PublicURL: cfg.publicURL, ClientID: cfg.googleID, ClientSecret: strings.TrimSpace(string(secret)), Domain: cfg.googleDomain,
		Store: st, Audit: svc.Audit, Log: log,
	})
	if err != nil {
		return err
	}
	u, _ := url.Parse(cfg.publicURL)
	ln, err := net.Listen("tcp", cfg.publicListen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           signin.Identify(web.Handler(web.Config{API: apiHandler, Hooks: hooks, Auth: signin.Handler(), Hosts: []string{u.Host}})),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("public listener", "err", err)
		}
	}()
	log.Info("serving Cot for a proxy, with Google sign-in", "listen", ln.Addr().String(), "url", cfg.publicURL)
	return nil
}

// updateScript fetches a release's installer, checks it against the
// release's checksums and runs it, which keeps every setting and restarts
// cotd. $1 is the version.
const updateScript = `set -euo pipefail
d=$(mktemp -d /var/tmp/cot-update.XXXXXX)
trap 'rm -rf "$d"' EXIT
cd "$d"
url=https://github.com/` + service.ReleaseRepo + `/releases/download/$1
curl -fsSL --retry 3 -o install.sh "$url/install.sh"
curl -fsSL --retry 3 -o SHA256SUMS "$url/SHA256SUMS"
grep ' install.sh$' SHA256SUMS | sha256sum -c --quiet -
bash install.sh --yes --version "$1"`

// selfUpdater updates Cot from the UI. Only a released cotd that runs as
// root under systemd can: the installer runs in a unit of its own, so that
// it outlives cotd, which it restarts.
func selfUpdater(log *slog.Logger) func(context.Context, string) error {
	if !service.ReleaseVersion.MatchString(version) || os.Geteuid() != 0 || os.Getenv("INVOCATION_ID") == "" {
		return nil
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return nil
	}
	return func(ctx context.Context, to string) error {
		if !service.ReleaseVersion.MatchString(to) {
			return fmt.Errorf("%q is not a version", to)
		}
		unit := "cot-update-" + strings.TrimPrefix(to, "v")
		out, err := exec.CommandContext(ctx, "systemd-run", "--unit", unit, "--collect", "--quiet",
			"--description", "Update Cot to "+to, "/bin/bash", "-c", updateScript, "bash", to).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		log.Info("updating Cot", "to", to, "unit", unit, "logs", "journalctl -u "+unit)
		return nil
	}
}
