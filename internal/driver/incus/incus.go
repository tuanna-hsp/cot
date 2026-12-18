// Package incus is the Milestone 1 compute driver: unprivileged Incus system
// containers on a btrfs (or ZFS) copy-on-write pool, with nested Docker.
//
// The mechanics are those proven in the proof of concept:
//   - Sandboxes run with security.idmap.isolated on a dedicated bridge whose
//     ACL rejects the host's addresses and the tailnet, with NIC port
//     isolation and a host nftables input guard.
//   - The in-sandbox agent listens on loopback only; the runner reaches it
//     through an Incus proxy device exposing a host Unix socket.
//   - Snapshots are freeze → snapshot → unfreeze, then a host-side credential
//     scan of the immutable snapshot rootfs.
//   - Clones are generalized through the file API before first boot.
package incus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	incus "github.com/lxc/incus/v6/client"
	"github.com/lxc/incus/v6/shared/api"

	"github.com/tuanna-hsp/cot/internal/credscan"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/vault"
)

const (
	// ACLName is the network ACL applied to the sandbox bridge.
	ACLName = "cot-sandbox"
	// NFTable is the host nftables table holding the input guard.
	NFTable = "cot"
	// AgentPort is the agent's loopback port inside every instance.
	AgentPort = 7701

	cfgKind = "user.cot.kind"
	// cfgRunner names the runner that made an instance, so that two
	// runners can share one Incus (as in tests). Older instances have none
	// and belong to the runner named "local".
	cfgRunner   = "user.cot.runner"
	cfgOwner    = "user.cot.owner"
	cfgSnapshot = "user.cot.snapshot"

	authDevicePrefix = "auth-"
)

// TailnetCIDRs are always rejected from sandboxes.
var TailnetCIDRs = []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}

// Config configures the driver.
type Config struct {
	Name               string  // runner name, "local"
	Pool               string  // storage pool, e.g. "default"
	PoolPath           string  // where the pool is mounted on the host; default /var/lib/incus/storage-pools/<pool>
	EnvironmentNetwork string  // bridge for Environments, e.g. "incusbr0"
	SandboxBridge      string  // dedicated sandbox bridge, e.g. "twbxbr0"
	SandboxCIDR        string  // gateway address/prefix of SandboxBridge, e.g. "10.78.0.1/24"
	AgentSockDir       string  // host directory for agent sockets
	EgressSockDir      string  // host directory for egress proxy sockets
	CADir              string  // the egress proxy's CA, e.g. /var/lib/cot/egress-ca
	VaultRoot          string  // e.g. /var/lib/cot/auth
	AgentBinary        string  // host path of the static cot-agent binary
	TrustBundle        string  // optional PEM bundle installed in Environments
	RegistryMirror     string  // optional Docker registry mirror URL
	ImageServer        string  // simplestreams server for base images
	MinFreeFraction    float64 // refuse clones below this pool headroom
	// ExtraDenyCIDRs are added to the sandbox egress deny list.
	ExtraDenyCIDRs []string
}

func (c *Config) defaults() {
	if c.Name == "" {
		c.Name = "local"
	}
	if c.Pool == "" {
		c.Pool = "default"
	}
	if c.PoolPath == "" {
		c.PoolPath = filepath.Join("/var/lib/incus/storage-pools", c.Pool)
	}
	if c.EnvironmentNetwork == "" {
		c.EnvironmentNetwork = "incusbr0"
	}
	if c.SandboxBridge == "" {
		c.SandboxBridge = "twbxbr0"
	}
	if c.SandboxCIDR == "" {
		c.SandboxCIDR = "10.78.0.1/24"
	}
	if c.AgentSockDir == "" {
		c.AgentSockDir = "/run/cot/agents"
	}
	if c.CADir == "" {
		c.CADir = "/var/lib/cot/egress-ca"
	}
	if c.EgressSockDir == "" {
		c.EgressSockDir = "/run/cot/egress"
	}
	if c.VaultRoot == "" {
		c.VaultRoot = "/var/lib/cot/auth"
	}
	if c.ImageServer == "" {
		c.ImageServer = "https://images.linuxcontainers.org"
	}
	if c.MinFreeFraction == 0 {
		c.MinFreeFraction = 0.15
	}
}

// Driver implements runner.Runner on the local Incus daemon.
type Driver struct {
	cfg   Config
	c     incus.InstanceServer
	vault vault.Vault
	// idmapMounts is set by Preflight from a real mount probe.
	idmapMounts bool
	preflight   runner.PreflightReport
	egress      *egress.Proxy
	// OnEgressDenied, if set, is told when a restricted Sandbox asks for a
	// host outside its allowlist.
	OnEgressDenied func(ref, host string)
}

var _ runner.Runner = (*Driver)(nil)

// New connects to the local Incus Unix socket.
func New(cfg Config) (*Driver, error) {
	cfg.defaults()
	c, err := incus.ConnectIncusUnix("", nil)
	if err != nil {
		return nil, fmt.Errorf("connect to incus: %w", err)
	}
	d := &Driver{cfg: cfg, c: c, vault: vault.Vault{Root: cfg.VaultRoot}}
	ca, err := egress.LoadCA(cfg.CADir)
	if err != nil {
		return nil, fmt.Errorf("egress proxy CA: %w", err)
	}
	d.egress = &egress.Proxy{CA: ca, Deny: d.egressDeny, Denied: func(ref, host string) {
		if d.OnEgressDenied != nil {
			d.OnEgressDenied(ref, host)
		}
	}}
	return d, nil
}

// ---------------------------------------------------------------------------
// Preflight & capabilities

// MinIncusVersion is the oldest Incus that detects idmapped mounts correctly
// on recent kernels. Ubuntu's 6.0.0 does not: its vault mounts fail, and
// every clone falls back to a slow full remap of its files.
var MinIncusVersion = [3]int{6, 0, 7}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.SplitN(strings.TrimSpace(v), ".", 3)
	if len(parts) < 2 {
		return out, false
	}
	for i, p := range parts {
		// "7-ubuntu" etc.
		digits := strings.FieldsFunc(p, func(r rune) bool { return r < '0' || r > '9' })
		if len(digits) == 0 {
			return out, false
		}
		n, err := strconv.Atoi(digits[0])
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func versionLess(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Preflight checks the host and records whether idmapped mounts work.
func (d *Driver) Preflight(ctx context.Context) (runner.PreflightReport, error) {
	s, _, err := d.c.GetServer()
	if err != nil {
		return runner.PreflightReport{}, err
	}
	rep := runner.PreflightReport{
		ServerVersion: s.Environment.ServerVersion,
		StorageDriver: s.Environment.Storage,
		Firewall:      s.Environment.Firewall,
	}
	v, ok := parseVersion(s.Environment.ServerVersion)
	switch {
	case !ok:
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("cannot parse Incus version %q", s.Environment.ServerVersion))
	case versionLess(v, MinIncusVersion):
		return rep, fmt.Errorf("Incus %s is too old: need >= %d.%d.%d (Zabbly LTS packages)", s.Environment.ServerVersion,
			MinIncusVersion[0], MinIncusVersion[1], MinIncusVersion[2])
	}
	pool, _, err := d.c.GetStoragePool(d.cfg.Pool)
	if err != nil {
		return rep, fmt.Errorf("storage pool %q: %w", d.cfg.Pool, err)
	}
	if pool.Driver != "btrfs" && pool.Driver != "zfs" {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("storage pool %q uses %s: clones are not copy-on-write; use btrfs or zfs", d.cfg.Pool, pool.Driver))
	}
	if rep.Firewall != "nftables" {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Incus firewall backend is %q; the host input guard needs nftables", rep.Firewall))
	}
	ok, msg := d.probeIdmappedMounts()
	rep.IdmappedMounts = ok
	d.idmapMounts = ok
	if !ok {
		rep.Warnings = append(rep.Warnings, "idmapped mounts unavailable ("+msg+"): dir_mount_rw credentials fall back to copy_in_writeback")
	}
	if _, err := os.Stat(d.cfg.AgentBinary); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("agent binary %q not found: environment create will fail", d.cfg.AgentBinary))
	}
	d.preflight = rep
	return rep, nil
}

// probeIdmappedMounts attempts a real idmapped bind mount of a directory on
// the vault's filesystem. Incus' kernel_features flag only reports syscall
// availability, not whether the filesystem accepts MOUNT_ATTR_IDMAP.
func (d *Driver) probeIdmappedMounts() (bool, string) {
	if err := os.MkdirAll(d.cfg.VaultRoot, 0o700); err != nil {
		return false, err.Error()
	}
	src, err := os.MkdirTemp(d.cfg.VaultRoot, ".idmap-probe-src-")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(src)
	dst, err := os.MkdirTemp("", "cot-idmap-probe-")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(dst)
	out, err := exec.Command("mount", "--bind", "-o", "X-mount.idmap=b:0:1000000:65536", src, dst).CombinedOutput()
	_ = exec.Command("umount", dst).Run()
	if err != nil {
		return false, strings.TrimSpace(string(out))
	}
	return true, "idmapped bind mount succeeded"
}

// Capabilities reports labels and pool capacity.
func (d *Driver) Capabilities(ctx context.Context) (runner.Info, error) {
	res, err := d.c.GetStoragePoolResources(d.cfg.Pool)
	if err != nil {
		return runner.Info{}, err
	}
	return runner.Info{
		Name:      d.cfg.Name,
		Driver:    "incus",
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Labels:    []string{runtime.GOOS, runtime.GOARCH, "incus"},
		PoolUsed:  res.Space.Used,
		PoolTotal: res.Space.Total,
		Preflight: d.preflight,
	}, nil
}

// ---------------------------------------------------------------------------
// Network policy

func (d *Driver) gateway() string {
	ip, _, _ := strings.Cut(d.cfg.SandboxCIDR, "/")
	return ip
}

// denyList returns the tailnet ranges plus every address of this host.
func (d *Driver) denyList() []string {
	deny := append([]string{}, TailnetCIDRs...)
	deny = append(deny, d.cfg.ExtraDenyCIDRs...)
	deny = append(deny, d.gateway()+"/32")
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.IsLinkLocalUnicast() {
			continue
		}
		if v4 := ipn.IP.To4(); v4 != nil {
			deny = append(deny, v4.String()+"/32")
		} else {
			deny = append(deny, ipn.IP.String()+"/128")
		}
	}
	sort.Strings(deny)
	return slices.Compact(deny)
}

// egressDeny is what the egress proxy never connects to: the tailnet and every
// network this host is on, its LAN and the sandbox bridges included. A
// restricted sandbox reaches the internet's allowed hosts and nothing near.
func (d *Driver) egressDeny() []netip.Prefix {
	deny := egress.ParsePrefixes(append(append([]string{}, TailnetCIDRs...), d.cfg.ExtraDenyCIDRs...))
	deny = append(deny, egress.ParsePrefixes([]string{d.cfg.SandboxCIDR})...)
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			deny = append(deny, p.Masked())
		}
	}
	return deny
}

// EnsureNetworkPolicy creates or refreshes the sandbox ACL, bridge and host
// input guard. Call it at startup and whenever host addresses change.
func (d *Driver) EnsureNetworkPolicy(ctx context.Context) error {
	put := api.NetworkACLPut{
		Description: "Cot sandbox isolation: no host, no tailnet",
		Egress: []api.NetworkACLRule{{
			Action:      "reject",
			Destination: strings.Join(d.denyList(), ","),
			State:       "enabled",
			Description: "host addresses + tailnet",
		}},
		Ingress: []api.NetworkACLRule{},
	}
	_, etag, err := d.c.GetNetworkACL(ACLName)
	if err != nil {
		err = d.c.CreateNetworkACL(api.NetworkACLsPost{NetworkACLPost: api.NetworkACLPost{Name: ACLName}, NetworkACLPut: put})
	} else {
		err = d.c.UpdateNetworkACL(ACLName, put, etag)
	}
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}

	netCfg := map[string]string{
		"ipv4.address":                         d.cfg.SandboxCIDR,
		"ipv4.nat":                             "true",
		"ipv6.address":                         "none",
		"security.acls":                        ACLName,
		"security.acls.default.egress.action":  "allow",
		"security.acls.default.ingress.action": "allow",
	}
	if _, netag, err := d.c.GetNetwork(d.cfg.SandboxBridge); err == nil {
		err = d.c.UpdateNetwork(d.cfg.SandboxBridge, api.NetworkPut{Config: netCfg, Description: "Cot sandboxes"}, netag)
		if err != nil {
			return fmt.Errorf("sandbox bridge: %w", err)
		}
	} else if err := d.c.CreateNetwork(api.NetworksPost{
		Name: d.cfg.SandboxBridge, Type: "bridge",
		NetworkPut: api.NetworkPut{Config: netCfg, Description: "Cot sandboxes"},
	}); err != nil {
		return fmt.Errorf("sandbox bridge: %w", err)
	}
	if err := d.ensureInputGuard(); err != nil {
		return err
	}
	if err := d.ensureDockerForward(); err != nil {
		return err
	}
	// Idempotent; the proxies of running Sandboxes did not survive a restart.
	return d.serveRunningEgress()
}

// ensureInputGuard installs a static nftables rule dropping everything from
// the sandbox bridge to the host except DHCP and DNS. It backs up the ACL if
// the host gains an address before the ACL is refreshed.
func (d *Driver) ensureInputGuard() error {
	br := d.cfg.SandboxBridge
	// One table per bridge, so that two runners on one host keep theirs.
	table := NFTable
	if br != "twbxbr0" {
		table += "_" + br
	}
	rules := fmt.Sprintf(`table inet %[1]s
delete table inet %[1]s
table inet %[1]s {
	chain input {
		type filter hook input priority filter - 10; policy accept;
		iifname %[2]q udp dport { 53, 67 } accept
		iifname %[2]q tcp dport 53 accept
		iifname %[2]q drop
	}
}
`, table, br)
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nftables input guard: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Instances

// ListInstances reports all Cot instances.
func (d *Driver) ListInstances(ctx context.Context) ([]runner.InstanceState, error) {
	insts, err := d.c.GetInstances(api.InstanceTypeAny)
	if err != nil {
		return nil, err
	}
	var out []runner.InstanceState
	for _, i := range insts {
		kind := i.Config[cfgKind]
		if kind == "" || !d.mine(i.Config) {
			continue
		}
		out = append(out, runner.InstanceState{
			Ref: i.Name, Kind: kind, Status: strings.ToLower(i.Status), Owner: i.Config[cfgOwner],
		})
	}
	return out, nil
}

// mine reports whether this runner made the instance.
func (d *Driver) mine(config map[string]string) bool {
	r := config[cfgRunner]
	return r == d.cfg.Name || (r == "" && d.cfg.Name == "local")
}

func (d *Driver) wrapNotFound(err error) error {
	if err != nil && api.StatusErrorCheck(err, http.StatusNotFound) {
		return fmt.Errorf("%w: %v", runner.ErrNotFound, err)
	}
	return err
}

func (d *Driver) state(ref, action string) error {
	op, err := d.c.UpdateInstanceState(ref, api.InstanceStatePut{Action: action, Timeout: 30, Force: action == "stop"}, "")
	if err != nil {
		return d.wrapNotFound(err)
	}
	return op.Wait()
}

func (d *Driver) status(ref string) (string, error) {
	st, _, err := d.c.GetInstanceState(ref)
	if err != nil {
		return "", d.wrapNotFound(err)
	}
	return strings.ToLower(st.Status), nil
}

// Start starts an instance (no-op if running) and gives it time to boot.
func (d *Driver) Start(ctx context.Context, ref string) error {
	s, err := d.status(ref)
	if err != nil {
		return err
	}
	if err := d.start(ref); err != nil {
		return err
	}
	if s == "stopped" {
		// A service that hangs must not keep people from repairing it in a shell.
		if err := d.waitBooted(ctx, ref, 15*time.Second); err != nil && ctx.Err() != nil {
			return err
		}
	}
	return nil
}

func (d *Driver) start(ref string) error {
	s, err := d.status(ref)
	if err != nil {
		return err
	}
	if s == "running" {
		return nil
	}
	if s == "frozen" {
		return d.state(ref, "unfreeze")
	}
	return d.state(ref, "start")
}

// Stop stops an instance (no-op if stopped).
func (d *Driver) Stop(ctx context.Context, ref string) error {
	d.egress.Stop(ref)
	s, err := d.status(ref)
	if err != nil {
		return err
	}
	if s == "stopped" {
		return nil
	}
	return d.state(ref, "stop")
}

// Delete stops and deletes an instance and its snapshots. Missing instances
// are not an error.
func (d *Driver) Delete(ctx context.Context, ref string) error {
	if err := d.Stop(ctx, ref); err != nil {
		if errors.Is(err, runner.ErrNotFound) {
			return nil
		}
		return err
	}
	op, err := d.c.DeleteInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	return op.Wait()
}

// ---------------------------------------------------------------------------
// Environments

const agentUnit = `[Unit]
Description=Cot in-sandbox agent
After=local-fs.target

[Service]
ExecStart=/usr/local/bin/cot-agent
Restart=always
RestartSec=1

[Install]
WantedBy=multi-user.target
`

// firstbootUnit regenerates per-clone identity. The runner empties
// /etc/machine-id (systemd mints a new one) and drops the marker before a
// clone's first boot.
const firstbootUnit = `[Unit]
Description=Cot clone generalization
ConditionPathExists=/etc/cot/firstboot
DefaultDependencies=no
After=local-fs.target
Before=ssh.service docker.service containerd.service cot-agent.service

[Service]
Type=oneshot
ExecStart=/bin/sh -c "rm -f /etc/ssh/ssh_host_*key*; if command -v ssh-keygen >/dev/null; then ssh-keygen -A; fi; rm -f /var/lib/docker/engine-id /etc/cot/firstboot"

[Install]
WantedBy=multi-user.target
`

const bootstrapScript = `set -e
id dev >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash dev
if [ -s /usr/local/share/ca-certificates/cot-trust.crt ] && command -v update-ca-certificates >/dev/null; then
  # --fresh rebuilds the whole bundle; a plain run can leave it stale on
  # first boot.
  update-ca-certificates --fresh >/dev/null
  first=$(sed -n '2p' /usr/local/share/ca-certificates/cot-trust.crt)
  grep -qF "$first" /etc/ssl/certs/ca-certificates.crt || { echo "trust bundle not installed" >&2; exit 1; }
fi
systemctl daemon-reload
systemctl start cot-agent || true
`

// CreateEnvironment launches an Environment from a base image and installs the
// Cot defaults: agent, first-boot generalization, trust bundle, registry
// mirror, git credential helper and the "dev" user (uid 1000).
func (d *Driver) CreateEnvironment(ctx context.Context, req runner.CreateEnvironmentReq) error {
	if req.VM {
		return errors.New("VM environments are not supported yet (Milestone 4); use a container environment")
	}
	agent, err := os.ReadFile(d.cfg.AgentBinary)
	if err != nil {
		return fmt.Errorf("read agent binary: %w", err)
	}
	op, err := d.c.CreateInstance(api.InstancesPost{
		Name: req.Ref,
		Type: api.InstanceTypeContainer,
		Source: api.InstanceSource{
			Type: "image", Server: d.cfg.ImageServer, Protocol: "simplestreams", Alias: req.Image, Mode: "pull",
		},
		InstancePut: api.InstancePut{
			Config: map[string]string{
				"security.nesting":                     "true",
				"security.syscalls.intercept.mknod":    "true",
				"security.syscalls.intercept.setxattr": "true",
				cfgKind:                                "environment",
				cfgRunner:                              d.cfg.Name,
			},
			Devices: map[string]map[string]string{
				"root": {"type": "disk", "path": "/", "pool": d.cfg.Pool},
				"eth0": {"type": "nic", "network": d.cfg.EnvironmentNetwork, "name": "eth0"},
			},
			Profiles: []string{},
		},
	})
	if err == nil {
		err = op.WaitContext(ctx)
	}
	if err != nil {
		return fmt.Errorf("create environment instance: %w", err)
	}

	// Install files before first boot through the file API.
	files := []struct {
		path    string
		content []byte
		mode    int
	}{
		{"/usr/local/bin/cot-agent", agent, 0o755},
		{"/etc/gitconfig", []byte("[credential \"https://github.com\"]\n\thelper = !gh auth git-credential\n"), 0o644},
	}
	if d.cfg.TrustBundle != "" {
		pem, err := os.ReadFile(d.cfg.TrustBundle)
		if err != nil {
			return fmt.Errorf("read trust bundle: %w", err)
		}
		files = append(files, struct {
			path    string
			content []byte
			mode    int
		}{"/usr/local/share/ca-certificates/cot-trust.crt", pem, 0o644})
	}
	if d.cfg.RegistryMirror != "" {
		js, _ := json.Marshal(map[string][]string{"registry-mirrors": {d.cfg.RegistryMirror}})
		files = append(files, struct {
			path    string
			content []byte
			mode    int
		}{"/etc/docker/daemon.json", append(js, '\n'), 0o644})
	}
	for _, f := range files {
		if err := d.pushFile(req.Ref, f.path, f.content, f.mode); err != nil {
			return fmt.Errorf("install %s: %w", f.path, err)
		}
	}
	if err := d.installUnits(req.Ref); err != nil {
		return err
	}
	if err := d.state(req.Ref, "start"); err != nil {
		return fmt.Errorf("start environment: %w", err)
	}
	// Wait for systemd to finish booting: early in boot it still mounts a
	// fresh tmpfs on /tmp, which breaks tools writing temp files.
	if err := d.waitBooted(ctx, req.Ref, 90*time.Second); err != nil {
		return err
	}
	res, err := d.Exec(ctx, req.Ref, runner.ExecReq{Command: []string{"sh", "-c", bootstrapScript}})
	if err != nil {
		return fmt.Errorf("bootstrap environment: %w", err)
	}
	if res.Exit != 0 {
		return fmt.Errorf("bootstrap environment exited %d: %s", res.Exit, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// installUnits writes and enables the agent's services.
func (d *Driver) installUnits(ref string) error {
	for unit, content := range map[string]string{"cot-agent.service": agentUnit, "cot-firstboot.service": firstbootUnit} {
		if err := d.pushFile(ref, "/etc/systemd/system/"+unit, []byte(content), 0o644); err != nil {
			return fmt.Errorf("install %s: %w", unit, err)
		}
		if err := d.c.CreateInstanceFile(ref, "/etc/systemd/system/multi-user.target.wants/"+unit, incus.InstanceFileArgs{
			Type: "symlink", Content: strings.NewReader("/etc/systemd/system/" + unit), WriteMode: "overwrite",
		}); err != nil {
			return fmt.Errorf("enable %s: %w", unit, err)
		}
	}
	return nil
}

// waitBooted polls until systemd reports the boot finished (running or
// degraded).
func (d *Driver) waitBooted(ctx context.Context, ref string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		res, err := d.Exec(ctx, ref, runner.ExecReq{Command: []string{"systemctl", "is-system-running"}})
		if err == nil {
			last = strings.TrimSpace(res.Stdout)
			if last == "running" || last == "degraded" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s did not finish booting in %s (systemd state %q)", ref, timeout, last)
}

// ---------------------------------------------------------------------------
// Snapshots

// SnapshotRef joins an environment ref and label.
func SnapshotRef(environmentRef, label string) string { return environmentRef + "/" + label }

// Snapshot freezes the Environment (if running), snapshots it, unfreezes it and
// scans the immutable snapshot rootfs on the host. Incus refuses exec into a
// frozen instance, and scanning the snapshot itself removes the race between
// scan and snapshot.
func (d *Driver) Snapshot(ctx context.Context, req runner.SnapshotReq) (runner.SnapshotResult, error) {
	var res runner.SnapshotResult
	st, err := d.status(req.EnvironmentRef)
	if err != nil {
		return res, err
	}
	start := time.Now()
	frozen := false
	if st == "running" {
		if err := d.state(req.EnvironmentRef, "freeze"); err != nil {
			return res, fmt.Errorf("freeze: %w", err)
		}
		frozen = true
	}
	op, err := d.c.CreateInstanceSnapshot(req.EnvironmentRef, api.InstanceSnapshotsPost{Name: req.Label})
	if err == nil {
		err = op.WaitContext(ctx)
	}
	if frozen {
		if uerr := d.state(req.EnvironmentRef, "unfreeze"); uerr != nil && err == nil {
			err = fmt.Errorf("unfreeze: %w", uerr)
		}
	}
	res.FreezeMS = time.Since(start).Milliseconds()
	if err != nil {
		return res, fmt.Errorf("snapshot: %w", err)
	}

	mark := time.Now()
	rootfs := filepath.Join(d.cfg.PoolPath, "containers-snapshots", req.EnvironmentRef, req.Label, "rootfs")
	var findings []credscan.Finding
	if _, err = os.Stat(rootfs); err == nil {
		findings, err = credscan.Scan(rootfs, credscan.DefaultRules)
	}
	res.ScanMS = time.Since(mark).Milliseconds()
	var blocking []credscan.Finding
	for _, f := range findings {
		if slices.Contains(req.AllowPaths, f.Path) {
			res.Overridden = append(res.Overridden, f)
		} else {
			blocking = append(blocking, f)
		}
	}
	if err != nil || len(blocking) > 0 {
		_ = d.DeleteSnapshot(ctx, req.EnvironmentRef, req.Label)
		if err != nil {
			return res, fmt.Errorf("credential scan (snapshot discarded): %w", err)
		}
		return res, &runner.ScanError{Findings: blocking}
	}
	res.Ref = SnapshotRef(req.EnvironmentRef, req.Label)
	return res, nil
}

// DeleteSnapshot deletes one snapshot; a missing one is not an error.
func (d *Driver) DeleteSnapshot(ctx context.Context, environmentRef, label string) error {
	op, err := d.c.DeleteInstanceSnapshot(environmentRef, label)
	if err != nil {
		if api.StatusErrorCheck(err, http.StatusNotFound) {
			return nil
		}
		return err
	}
	return op.Wait()
}

// ---------------------------------------------------------------------------
// Sandboxes

func (d *Driver) effective(h harness.Harness) harness.Strategy {
	if h.Strategy == harness.DirMountRW && !d.idmapMounts {
		return harness.CopyInWriteback
	}
	return h.Strategy
}

// authDevice returns the disk device mounting the owner's vault dir for h.
// The path is derived here from (owner, harness); callers can't influence it.
func (d *Driver) authDevice(owner string, h harness.Harness) (map[string]string, error) {
	src, err := d.vault.Ensure(owner, h.ID)
	if err != nil {
		return nil, err
	}
	return map[string]string{"type": "disk", "source": src, "path": h.MountPath(), "shift": "true"}, nil
}

// AgentSocket is the host Unix socket for an instance's agent.
func (d *Driver) AgentSocket(ref string) string {
	return filepath.Join(d.cfg.AgentSockDir, ref+".sock")
}

func (d *Driver) checkHeadroom() error {
	res, err := d.c.GetStoragePoolResources(d.cfg.Pool)
	if err != nil {
		return err
	}
	if res.Space.Total == 0 {
		return nil
	}
	free := float64(res.Space.Total-res.Space.Used) / float64(res.Space.Total)
	if free < d.cfg.MinFreeFraction {
		return fmt.Errorf("storage pool %s has %.0f%% free, below the %.0f%% headroom; delete sandboxes or snapshots",
			d.cfg.Pool, free*100, d.cfg.MinFreeFraction*100)
	}
	return nil
}

// Clone creates an isolated Sandbox for req.Owner and waits for its agent.
func (d *Driver) Clone(ctx context.Context, req runner.CloneReq) (runner.CloneResult, error) {
	start := time.Now()
	if err := d.checkHeadroom(); err != nil {
		return runner.CloneResult{}, err
	}
	devices := map[string]map[string]string{
		"root": {"type": "disk", "path": "/", "pool": d.cfg.Pool},
		"agent": {
			"type": "proxy", "bind": "host", "mode": "0600",
			"listen":  "unix:" + d.AgentSocket(req.Ref),
			"connect": "tcp:127.0.0.1:" + strconv.Itoa(AgentPort),
		},
	}
	if req.Limits.DiskSize != "" {
		devices["root"]["size"] = req.Limits.DiskSize
	}
	for _, h := range req.Creds {
		if d.effective(h) != harness.DirMountRW {
			continue
		}
		dev, err := d.authDevice(req.Owner, h)
		if err != nil {
			return runner.CloneResult{}, err
		}
		devices[authDevicePrefix+h.ID] = dev
	}
	config := map[string]string{
		"security.idmap.isolated": "true",
		cfgKind:                   "sandbox",
		cfgRunner:                 d.cfg.Name,
		cfgOwner:                  req.Owner,
		cfgSnapshot:               req.SnapshotRef,
	}
	if err := d.egressConfig(req.Ref, req.Egress, config, devices); err != nil {
		return runner.CloneResult{}, err
	}
	if req.Limits.CPU != "" {
		config["limits.cpu"] = req.Limits.CPU
	}
	if req.Limits.Memory != "" {
		config["limits.memory"] = req.Limits.Memory
	}
	op, err := d.c.CreateInstance(api.InstancesPost{
		Name:   req.Ref,
		Type:   api.InstanceTypeContainer,
		Source: api.InstanceSource{Type: "copy", Source: req.SnapshotRef},
		InstancePut: api.InstancePut{
			Config: config, Devices: devices, Profiles: []string{},
		},
	})
	if err == nil {
		err = op.WaitContext(ctx)
	}
	if err != nil {
		return runner.CloneResult{}, fmt.Errorf("copy snapshot: %w", err)
	}

	// Generalize before first boot (FR-1.6).
	if err := d.pushFile(req.Ref, "/etc/machine-id", nil, 0o444); err != nil {
		return runner.CloneResult{}, fmt.Errorf("generalize machine-id: %w", err)
	}
	if err := d.pushFile(req.Ref, "/etc/cot/firstboot", []byte("1\n"), 0o644); err != nil {
		return runner.CloneResult{}, fmt.Errorf("generalize marker: %w", err)
	}
	if req.AgentToken != "" {
		if err := d.pushFile(req.Ref, proto.AgentTokenPath, []byte(req.AgentToken+"\n"), 0o600); err != nil {
			return runner.CloneResult{}, fmt.Errorf("agent token: %w", err)
		}
	}
	if err := d.StartSandbox(ctx, req.Ref, req.Owner, req.Creds); err != nil {
		return runner.CloneResult{}, err
	}
	return runner.CloneResult{TotalMS: time.Since(start).Milliseconds()}, nil
}

// cfgAgent records the hash of the agent binary installed in a Sandbox.
const cfgAgent = "user.cot.agent-sha256"

// updateAgent installs the current agent binary in a stopped Sandbox whose
// snapshot or last start had another one.
func (d *Driver) updateAgent(ref string) error {
	bin, err := os.ReadFile(d.cfg.AgentBinary)
	if err != nil {
		return fmt.Errorf("read agent binary: %w", err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(bin))
	inst, etag, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	if inst.Config[cfgAgent] == sum {
		return nil
	}
	if err := d.pushFile(ref, "/usr/local/bin/cot-agent", bin, 0o755); err != nil {
		return fmt.Errorf("install agent: %w", err)
	}
	put := inst.Writable()
	put.Config[cfgAgent] = sum
	op, err := d.c.UpdateInstance(ref, put, etag)
	if err != nil {
		return err
	}
	return op.Wait()
}

// StartSandbox starts a Sandbox, waits for its agent and copies credentials in.
func (d *Driver) StartSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	// Incus binds the agent's socket here; /run is empty after a reboot.
	if err := os.MkdirAll(d.cfg.AgentSockDir, 0o700); err != nil {
		return err
	}
	if st, err := d.status(ref); err != nil {
		return err
	} else if st == "stopped" {
		if err := d.updateAgent(ref); err != nil {
			return err
		}
		if err := d.ensureEgressDevice(ref); err != nil {
			return err
		}
	}
	if err := d.serveEgress(ref); err != nil {
		return err
	}
	if err := d.start(ref); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	if err := d.WaitAgent(ctx, ref, 60*time.Second); err != nil {
		return err
	}
	if err := d.installCA(ctx, ref); err != nil {
		return err
	}
	return d.copyIn(ref, owner, creds)
}

// installCA makes the sandbox trust the egress proxy's CA, so that the proxy
// can put secrets into requests. It runs update-ca-certificates only when the
// certificate changed.
func (d *Driver) installCA(ctx context.Context, ref string) error {
	script := `set -e; f=` + egress.CertPath + `; t=$(mktemp); cat > "$t"
if cmp -s "$t" "$f"; then rm -f "$t"; exit 0; fi
mkdir -p "$(dirname "$f")"; mv "$t" "$f"; chmod 644 "$f"
if command -v update-ca-certificates >/dev/null; then update-ca-certificates >/dev/null 2>&1
elif command -v update-ca-trust >/dev/null; then cp "$f" /etc/pki/ca-trust/source/anchors/ && update-ca-trust; fi`
	res, err := d.Exec(ctx, ref, runner.ExecReq{Command: []string{"sh", "-c", script}, Stdin: string(d.egress.CA.PEM())})
	if err != nil {
		return fmt.Errorf("install the egress proxy's certificate: %w", err)
	}
	if res.Exit != 0 {
		return fmt.Errorf("install the egress proxy's certificate: %s", strings.TrimSpace(res.Stderr))
	}
	return nil
}

// ensureEgressDevice gives a Sandbox made before every Sandbox had a proxy
// its proxy device.
func (d *Driver) ensureEgressDevice(ref string) error {
	inst, etag, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	if _, ok := inst.Devices["egress"]; ok {
		return nil
	}
	put := inst.Writable()
	if put.Devices == nil {
		put.Devices = map[string]map[string]string{}
	}
	if err := d.egressConfig(ref, policyOf(inst.Config), put.Config, put.Devices); err != nil {
		return err
	}
	op, err := d.c.UpdateInstance(ref, put, etag)
	if err == nil {
		err = op.Wait()
	}
	return err
}

// SetSecrets gives the egress proxy of a Sandbox the secrets that its
// placeholders stand for. They are kept in memory only.
func (d *Driver) SetSecrets(_ context.Context, ref string, secrets []egress.Secret) error {
	d.egress.SetSecrets(ref, secrets)
	return nil
}

// ---------------------------------------------------------------------------
// Egress

// cfgEgress holds a Sandbox's egress.Policy as JSON. The guest can read it;
// it is no secret.
const cfgEgress = "user.cot.egress"

func (d *Driver) egressSocket(ref string) string {
	return filepath.Join(d.cfg.EgressSockDir, ref+".sock")
}

// egressConfig sets the instance config and devices for policy p. Every
// Sandbox has the proxy; a restricted one has no network card besides.
func (d *Driver) egressConfig(ref string, p egress.Policy, config map[string]string, devices map[string]map[string]string) error {
	devices["egress"] = map[string]string{
		"type": "proxy", "bind": "instance",
		"listen":  "tcp:127.0.0.1:" + strconv.Itoa(egress.Port),
		"connect": "unix:" + d.egressSocket(ref),
	}
	if !p.Restricted {
		delete(config, cfgEgress)
		devices["eth0"] = map[string]string{
			"type": "nic", "network": d.cfg.SandboxBridge, "name": "eth0",
			"security.port_isolation": "true",
		}
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	config[cfgEgress] = string(b)
	// "none" also hides a network card that the snapshot brought along.
	devices["eth0"] = map[string]string{"type": "none"}
	return nil
}

// SetEgress changes a Sandbox's egress policy. A running Sandbox gets the
// new network card or proxy at once; its processes keep the environment
// variables they started with.
func (d *Driver) SetEgress(ctx context.Context, ref string, p egress.Policy) error {
	inst, etag, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	put := inst.Writable()
	if put.Config == nil {
		put.Config = map[string]string{}
	}
	if put.Devices == nil {
		put.Devices = map[string]map[string]string{}
	}
	if err := d.egressConfig(ref, p, put.Config, put.Devices); err != nil {
		return err
	}
	if strings.EqualFold(inst.Status, "running") {
		if err := d.servePolicy(ref, p); err != nil {
			return err
		}
	}
	op, err := d.c.UpdateInstance(ref, put, etag)
	if err == nil {
		err = op.Wait()
	}
	if err != nil {
		return fmt.Errorf("egress: %w", err)
	}
	return nil
}

func (d *Driver) servePolicy(ref string, p egress.Policy) error {
	if err := os.MkdirAll(d.cfg.EgressSockDir, 0o700); err != nil {
		return err
	}
	return d.egress.Serve(ref, d.egressSocket(ref), p)
}

// serveEgress serves the egress proxy of a Sandbox from its stored policy.
func (d *Driver) serveEgress(ref string) error {
	inst, _, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	return d.servePolicy(ref, policyOf(inst.Config))
}

func policyOf(config map[string]string) egress.Policy {
	var p egress.Policy
	if v := config[cfgEgress]; v != "" {
		if err := json.Unmarshal([]byte(v), &p); err != nil {
			// A policy that cannot be read allows nothing.
			return egress.Policy{Restricted: true}
		}
	}
	return p
}

// serveRunningEgress serves the proxies of Sandboxes that run while cotd
// starts.
func (d *Driver) serveRunningEgress() error {
	insts, err := d.c.GetInstances(api.InstanceTypeAny)
	if err != nil {
		return err
	}
	for _, i := range insts {
		if i.Config[cfgKind] == "sandbox" && d.mine(i.Config) && strings.EqualFold(i.Status, "running") {
			if err := d.ensureEgressDevice(i.Name); err != nil {
				return fmt.Errorf("%s: %w", i.Name, err)
			}
			if err := d.servePolicy(i.Name, policyOf(i.Config)); err != nil {
				return fmt.Errorf("%s: %w", i.Name, err)
			}
		}
	}
	return nil
}

// StopSandbox writes credentials back and stops the Sandbox.
func (d *Driver) StopSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	if s, err := d.status(ref); err == nil && s == "running" {
		if err := d.writeBack(ref, owner, creds); err != nil {
			return fmt.Errorf("write back credentials: %w", err)
		}
	}
	return d.Stop(ctx, ref)
}

// copyIn pushes vault files for copy_in_writeback harnesses. The file API
// translates ownership into the sandbox's isolated idmap.
func (d *Driver) copyIn(ref, owner string, creds []harness.Harness) error {
	for _, h := range creds {
		if d.effective(h) != harness.CopyInWriteback {
			continue
		}
		src, err := d.vault.Ensure(owner, h.ID)
		if err != nil {
			return err
		}
		dir := h.MountPath()
		for _, p := range []string{"/opt/cot", harness.AuthMountRoot, dir} {
			_ = d.c.CreateInstanceFile(ref, p, incus.InstanceFileArgs{Type: "directory", Mode: 0o700, UID: vault.SandboxUID, GID: vault.SandboxUID})
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			data, err := os.ReadFile(filepath.Join(src, e.Name()))
			if err != nil {
				return err
			}
			if err := d.c.CreateInstanceFile(ref, dir+"/"+e.Name(), incus.InstanceFileArgs{
				Content: bytes.NewReader(data), Type: "file", Mode: 0o600,
				UID: vault.SandboxUID, GID: vault.SandboxUID, WriteMode: "overwrite",
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeBack pulls copy_in_writeback files into the owner's vault. Last writer
// wins.
func (d *Driver) writeBack(ref, owner string, creds []harness.Harness) error {
	for _, h := range creds {
		if d.effective(h) != harness.CopyInWriteback {
			continue
		}
		dir := h.MountPath()
		_, resp, err := d.c.GetInstanceFile(ref, dir)
		if err != nil {
			continue // nothing there yet
		}
		for _, entry := range resp.Entries {
			if entry == "." || entry == ".." || filepath.Base(entry) != entry {
				continue
			}
			rc, fresp, err := d.c.GetInstanceFile(ref, dir+"/"+entry)
			if err != nil {
				continue
			}
			if fresp.Type != "file" {
				rc.Close()
				continue
			}
			data, err := io.ReadAll(io.LimitReader(rc, 16<<20))
			rc.Close()
			if err != nil {
				return err
			}
			if err := d.vault.WriteFile(owner, h.ID, entry, data); err != nil {
				return err
			}
		}
	}
	return nil
}

// AttachCredentials hot-adds the owner's directory credentials.
func (d *Driver) AttachCredentials(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	inst, etag, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	if got := inst.Config[cfgOwner]; got != owner {
		return fmt.Errorf("refusing to attach %s's credentials to a sandbox owned by %q", owner, got)
	}
	changed := false
	for _, h := range creds {
		if d.effective(h) != harness.DirMountRW {
			continue
		}
		dev, err := d.authDevice(owner, h)
		if err != nil {
			return err
		}
		inst.Devices[authDevicePrefix+h.ID] = dev
		changed = true
	}
	if changed {
		op, err := d.c.UpdateInstance(ref, inst.Writable(), etag)
		if err != nil {
			return err
		}
		if err := op.Wait(); err != nil {
			return err
		}
	}
	if inst.StatusCode == api.Running {
		return d.copyIn(ref, owner, creds)
	}
	return nil
}

// DetachCredentials hot-removes every credential device and deletes copied-in
// credentials (instant revocation on offboarding).
func (d *Driver) DetachCredentials(ctx context.Context, ref string) error {
	inst, etag, err := d.c.GetInstance(ref)
	if err != nil {
		return d.wrapNotFound(err)
	}
	changed := false
	for name := range inst.Devices {
		if strings.HasPrefix(name, authDevicePrefix) {
			delete(inst.Devices, name)
			changed = true
		}
	}
	if changed {
		op, err := d.c.UpdateInstance(ref, inst.Writable(), etag)
		if err != nil {
			return err
		}
		if err := op.Wait(); err != nil {
			return err
		}
	}
	if inst.StatusCode == api.Running {
		_, _ = d.Exec(ctx, ref, runner.ExecReq{Command: []string{"rm", "-rf", harness.AuthMountRoot}})
	}
	return nil
}

// ---------------------------------------------------------------------------
// Vault

func (d *Driver) WriteVaultFile(ctx context.Context, owner, harnessID, name string, data []byte) error {
	return d.vault.WriteFile(owner, harnessID, name, data)
}

func (d *Driver) ReadVaultFile(ctx context.Context, owner, harnessID, name string) ([]byte, error) {
	return d.vault.ReadFile(owner, harnessID, name)
}

func (d *Driver) HasVaultFile(_ context.Context, owner, harnessID, name string) bool {
	return d.vault.HasFile(owner, harnessID, name)
}

func (d *Driver) RemoveVaultHarness(ctx context.Context, owner, harnessID string) error {
	return d.vault.RemoveHarness(owner, harnessID)
}

func (d *Driver) ExportVault(_ context.Context, owner, harnessID string, names []string) (map[string][]byte, error) {
	return d.vault.Export(owner, harnessID, names)
}

func (d *Driver) ImportVault(_ context.Context, owner, harnessID string, files map[string][]byte) error {
	return d.vault.Import(owner, harnessID, files)
}

func (d *Driver) WipeUserVault(ctx context.Context, owner string) error {
	return d.vault.WipeUser(owner)
}

// ---------------------------------------------------------------------------
// Agent

// WaitAgent polls the agent over its host Unix socket until it answers.
func (d *Driver) WaitAgent(ctx context.Context, ref string, timeout time.Duration) error {
	sock := d.AgentSocket(ref)
	client := &http.Client{
		Timeout: time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", sock)
		}},
	}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://agent/healthz")
		if err == nil {
			var h struct {
				OK bool `json:"ok"`
			}
			err = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if err == nil && h.OK {
				return nil
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return fmt.Errorf("agent in %s not ready after %s: %v", ref, timeout, last)
}

// ---------------------------------------------------------------------------
// Exec

func execEnv(uid uint32, env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = v
	}
	if _, ok := out["HOME"]; !ok {
		if uid == 0 {
			out["HOME"] = "/root"
		} else {
			out["HOME"] = "/home/dev"
		}
	}
	if _, ok := out["PATH"]; !ok {
		out["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	if uid != 0 {
		out["USER"] = "dev"
	}
	return out
}

// dropTo runs cmd as uid with its supplementary groups (e.g. docker). Incus
// exec sets only uid/gid, so non-root commands start as root and drop
// privileges with setpriv --init-groups, like a login would.
func dropTo(uid uint32, cmd []string) []string {
	if uid == 0 {
		return cmd
	}
	u := strconv.FormatUint(uint64(uid), 10)
	return append([]string{"setpriv", "--reuid=" + u, "--regid=" + u, "--init-groups", "--"}, cmd...)
}

func exitCode(op incus.Operation) int {
	if v, ok := op.Get().Metadata["return"].(float64); ok {
		return int(v)
	}
	return -1
}

// Exec runs a command and waits for it.
func (d *Driver) Exec(ctx context.Context, ref string, req runner.ExecReq) (runner.ExecResult, error) {
	var stdout, stderr bytes.Buffer
	done := make(chan bool)
	op, err := d.c.ExecInstance(ref, api.InstanceExecPost{
		Command: dropTo(req.UID, req.Command), WaitForWS: true, Environment: execEnv(req.UID, req.Env),
		Cwd: req.Cwd,
	}, &incus.InstanceExecArgs{Stdin: strings.NewReader(req.Stdin), Stdout: &stdout, Stderr: &stderr, DataDone: done})
	if err != nil {
		return runner.ExecResult{}, d.wrapNotFound(err)
	}
	if err := op.WaitContext(ctx); err != nil {
		return runner.ExecResult{}, err
	}
	<-done
	return runner.ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), Exit: exitCode(op)}, nil
}

// Attach runs an interactive command on a PTY wired to stream and returns its
// exit code.
func (d *Driver) Attach(ctx context.Context, ref string, req runner.AttachReq, stream io.ReadWriter) (int, error) {
	env := execEnv(req.UID, req.Env)
	if _, ok := env["TERM"]; !ok {
		env["TERM"] = "xterm-256color"
	}
	done := make(chan bool)
	op, err := d.c.ExecInstance(ref, api.InstanceExecPost{
		Command: dropTo(req.UID, req.Command), WaitForWS: true, Interactive: true, Environment: env,
		Width: req.Width, Height: req.Height, Cwd: req.Cwd,
	}, &incus.InstanceExecArgs{Stdin: io.NopCloser(stream), Stdout: stream, Stderr: stream, DataDone: done,
		Control: func(conn *websocket.Conn) {
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					// Incus keeps the command running when its streams close.
					_ = conn.WriteJSON(api.InstanceExecControl{Command: "signal", Signal: int(syscall.SIGHUP)})
					return
				case sz, ok := <-req.Resize:
					if !ok {
						return
					}
					_ = conn.WriteJSON(api.InstanceExecControl{Command: "window-resize", Args: map[string]string{
						"width": strconv.Itoa(sz.Width), "height": strconv.Itoa(sz.Height),
					}})
				}
			}
		}})
	if err != nil {
		return -1, d.wrapNotFound(err)
	}
	err = op.WaitContext(ctx)
	// On cancel, this leaves time for the hangup signal.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	if err != nil {
		return -1, err
	}
	return exitCode(op), nil
}

// DialAgent connects to the sandbox agent through its host Unix socket.
func (d *Driver) DialAgent(ctx context.Context, ref string) (net.Conn, error) {
	var nd net.Dialer
	return nd.DialContext(ctx, "unix", d.AgentSocket(ref))
}

func (d *Driver) pushFile(ref, path string, content []byte, mode int) error {
	_ = d.c.CreateInstanceFile(ref, filepath.Dir(path), incus.InstanceFileArgs{Type: "directory", Mode: 0o755})
	return d.c.CreateInstanceFile(ref, path, incus.InstanceFileArgs{
		Content: bytes.NewReader(content), Mode: mode, Type: "file", WriteMode: "overwrite",
	})
}
