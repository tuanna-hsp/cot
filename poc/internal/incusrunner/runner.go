// Package incusrunner is a PoC subset of internal/runner.Runner backed by the
// official Incus Go SDK. It exercises the Milestone 1 mechanics the design
// depends on: credential-scanned snapshots, isolated clones with per-user
// credential mounts, network isolation, limits, and agent reachability.
package incusrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	incus "github.com/lxc/incus/v6/client"
	"github.com/lxc/incus/v6/shared/api"

	"github.com/sugetek/twinbox/poc/internal/credscan"
	"github.com/sugetek/twinbox/poc/internal/vault"
)

const (
	// ACLName is the network ACL applied to the sandbox bridge.
	ACLName = "twinbox-sandbox"
	// SandboxBridge is a dedicated bridge for sandboxes. Incus 6.0 LTS only
	// supports ACLs at network level for bridges (not per NIC), so sandboxes
	// get their own bridge carrying the ACL; Templates stay on incusbr0.
	SandboxBridge = "twbxbr0"
	// SandboxGateway is the host's address on the sandbox bridge.
	SandboxGateway = "10.78.0.1"
	// AgentSockDir holds one host Unix socket per sandbox agent.
	AgentSockDir = "/run/twinbox/agents"
	// AuthMountRoot is the neutral in-sandbox mount point for credentials.
	AuthMountRoot = "/opt/twinbox/auth"
)

// Strategy is a Credential Adapter delivery strategy.
type Strategy string

const (
	EnvToken   Strategy = "env_token"
	DirMountRW Strategy = "dir_mount_rw"
	// CopyInWriteback pushes the vault files into the sandbox after start and
	// pulls them back on stop. Used for dir_mount_rw harnesses when the host
	// cannot do idmapped mounts (a shifted bind mount is then impossible across
	// isolated idmaps).
	CopyInWriteback Strategy = "copy_in_writeback"
)

// HarnessCred describes how one harness gets its owner's credentials.
type HarnessCred struct {
	Harness      string
	Strategy     Strategy
	ConfigDirEnv string // e.g. CODEX_HOME, for dir_mount_rw
}

// Limits are per-sandbox resource limits.
type Limits struct {
	CPU      string // e.g. "2"
	Memory   string // e.g. "2GiB"
	DiskSize string // e.g. "10GiB"
}

// Runner is the PoC Incus runner.
type Runner struct {
	C     incus.InstanceServer
	Pool  string
	Vault vault.Vault
	// MinFreeFraction is the storage headroom below which clones are refused.
	MinFreeFraction float64
	// IdmapMounts is true when the host kernel/filesystem really supports
	// idmapped mounts (probed, not taken from Incus' kernel_features).
	IdmapMounts bool
}

// ProbeIdmappedMounts attempts a real idmapped bind mount of a directory on
// the vault's filesystem. Incus' kernel_features flag only reports syscall
// availability, not whether the filesystem accepts MOUNT_ATTR_IDMAP.
func (r *Runner) ProbeIdmappedMounts() (bool, string) {
	if err := os.MkdirAll(r.Vault.Root, 0o700); err != nil {
		return false, err.Error()
	}
	src, err := os.MkdirTemp(r.Vault.Root, ".idmap-probe-src-")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(src)
	dst, err := os.MkdirTemp("", "idmap-probe-dst-")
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

// Connect opens the local Incus Unix socket.
func Connect(pool string, v vault.Vault) (*Runner, error) {
	c, err := incus.ConnectIncusUnix("", nil)
	if err != nil {
		return nil, err
	}
	return &Runner{C: c, Pool: pool, Vault: v, MinFreeFraction: 0.15}, nil
}

// ---------------------------------------------------------------------------
// Capabilities

type Capabilities struct {
	ServerVersion string
	Driver        string
	StorageDriver string
	Firewall      string
	IdmappedMount bool
	PoolUsed      uint64
	PoolTotal     uint64
}

func (r *Runner) Capabilities() (Capabilities, error) {
	s, _, err := r.C.GetServer()
	if err != nil {
		return Capabilities{}, err
	}
	res, err := r.C.GetStoragePoolResources(r.Pool)
	if err != nil {
		return Capabilities{}, err
	}
	return Capabilities{
		ServerVersion: s.Environment.ServerVersion,
		Driver:        s.Environment.Driver,
		StorageDriver: s.Environment.Storage,
		Firewall:      s.Environment.Firewall,
		IdmappedMount: s.Environment.KernelFeatures["idmapped_mounts"] == "true",
		PoolUsed:      res.Space.Used,
		PoolTotal:     res.Space.Total,
	}, nil
}

// ---------------------------------------------------------------------------
// Network policy

// EnsureNetworkPolicy creates/updates the sandbox ACL. denyCIDRs should hold
// the tailnet ranges and every host address (bridge gateway, LAN, Tailscale).
func (r *Runner) EnsureNetworkPolicy(denyCIDRs []string) error {
	put := api.NetworkACLPut{
		Description: "Twinbox sandbox isolation: no host, no tailnet",
		Egress: []api.NetworkACLRule{{
			Action:      "reject",
			Destination: strings.Join(denyCIDRs, ","),
			State:       "enabled",
			Description: "host addresses + tailnet",
		}},
		Ingress: []api.NetworkACLRule{},
	}
	_, etag, err := r.C.GetNetworkACL(ACLName)
	if err != nil {
		err = r.C.CreateNetworkACL(api.NetworkACLsPost{NetworkACLPost: api.NetworkACLPost{Name: ACLName}, NetworkACLPut: put})
	} else {
		err = r.C.UpdateNetworkACL(ACLName, put, etag)
	}
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}

	netCfg := map[string]string{
		"ipv4.address":                         SandboxGateway + "/24",
		"ipv4.nat":                             "true",
		"ipv6.address":                         "none",
		"security.acls":                        ACLName,
		"security.acls.default.egress.action":  "allow",
		"security.acls.default.ingress.action": "allow",
	}
	if _, netag, err := r.C.GetNetwork(SandboxBridge); err == nil {
		return r.C.UpdateNetwork(SandboxBridge, api.NetworkPut{Config: netCfg, Description: "Twinbox sandboxes"}, netag)
	}
	return r.C.CreateNetwork(api.NetworksPost{
		Name:       SandboxBridge,
		Type:       "bridge",
		NetworkPut: api.NetworkPut{Config: netCfg, Description: "Twinbox sandboxes"},
	})
}

// ---------------------------------------------------------------------------
// Snapshot

// ScanError is returned when a snapshot contains credentials.
type ScanError struct{ Findings []credscan.Finding }

func (e *ScanError) Error() string {
	var b strings.Builder
	b.WriteString("credential scan failed; snapshot discarded:")
	for _, f := range e.Findings {
		fmt.Fprintf(&b, "\n  %s (%s)", f.Path, f.Why)
	}
	return b.String()
}

// SnapshotTimings reports where time went.
type SnapshotTimings struct{ Freeze, Snapshot, Unfreeze, Scan time.Duration }

// Snapshot freezes the Template, snapshots it, unfreezes it, then scans the
// immutable snapshot rootfs on the host. A dirty snapshot is deleted.
func (r *Runner) Snapshot(template, label string) (SnapshotTimings, error) {
	var t SnapshotTimings
	mark := time.Now()
	if err := r.state(template, "freeze"); err != nil {
		return t, fmt.Errorf("freeze: %w", err)
	}
	t.Freeze = time.Since(mark)

	mark = time.Now()
	op, err := r.C.CreateInstanceSnapshot(template, api.InstanceSnapshotsPost{Name: label})
	if err == nil {
		err = op.Wait()
	}
	t.Snapshot = time.Since(mark)

	mark = time.Now()
	if uerr := r.state(template, "unfreeze"); uerr != nil && err == nil {
		err = fmt.Errorf("unfreeze: %w", uerr)
	}
	t.Unfreeze = time.Since(mark)
	if err != nil {
		return t, fmt.Errorf("snapshot: %w", err)
	}

	mark = time.Now()
	rootfs := filepath.Join("/var/lib/incus/storage-pools", r.Pool, "containers-snapshots", template, label, "rootfs")
	findings, err := credscan.Scan(rootfs, credscan.DefaultRules)
	t.Scan = time.Since(mark)
	if err != nil || len(findings) > 0 {
		if op, derr := r.C.DeleteInstanceSnapshot(template, label); derr == nil {
			_ = op.Wait()
		}
		if err != nil {
			return t, fmt.Errorf("scan: %w", err)
		}
		return t, &ScanError{Findings: findings}
	}
	return t, nil
}

func (r *Runner) DeleteSnapshot(template, label string) error {
	op, err := r.C.DeleteInstanceSnapshot(template, label)
	if err != nil {
		return err
	}
	return op.Wait()
}

// ---------------------------------------------------------------------------
// Clone

// CloneReq never carries filesystem paths: only the owner and harness list.
type CloneReq struct {
	Name     string
	Snapshot string // "template/label"
	Owner    string
	Creds    []HarnessCred
	Limits   Limits
	// SharedIdmap disables security.idmap.isolated (comparison runs only).
	SharedIdmap bool
}

// CloneTimings splits clone latency into phases.
type CloneTimings struct {
	Copy, Generalize, Start, AgentReady, CredsCopy, Total time.Duration
}

// Clone creates an isolated sandbox for req.Owner and waits for its agent.
func (r *Runner) Clone(ctx context.Context, req CloneReq) (CloneTimings, error) {
	var t CloneTimings
	start := time.Now()

	if err := r.checkHeadroom(); err != nil {
		return t, err
	}

	devices := map[string]map[string]string{
		"eth0": {
			"type":                    "nic",
			"network":                 SandboxBridge,
			"name":                    "eth0",
			"security.port_isolation": "true",
		},
		"root": {"type": "disk", "path": "/", "pool": r.Pool},
		"agent": {
			"type":    "proxy",
			"listen":  "unix:" + AgentSocket(req.Name),
			"connect": "tcp:127.0.0.1:7701",
			"bind":    "host",
			"mode":    "0600",
		},
	}
	if req.Limits.DiskSize != "" {
		devices["root"]["size"] = req.Limits.DiskSize
	}
	for _, c := range req.Creds {
		if r.effective(c) != DirMountRW {
			continue
		}
		// The runner derives the path itself from the owner; callers can't
		// influence it beyond (owner, harness), both strictly validated.
		src, err := r.Vault.Ensure(req.Owner, c.Harness)
		if err != nil {
			return t, err
		}
		devices["auth-"+c.Harness] = map[string]string{
			"type":   "disk",
			"source": src,
			"path":   AuthMountRoot + "/" + c.Harness,
			"shift":  "true",
		}
	}

	config := map[string]string{
		"security.idmap.isolated": strconv.FormatBool(!req.SharedIdmap),
		"user.twinbox.owner":      req.Owner,
		"user.twinbox.snapshot":   req.Snapshot,
	}
	if req.Limits.CPU != "" {
		config["limits.cpu"] = req.Limits.CPU
	}
	if req.Limits.Memory != "" {
		config["limits.memory"] = req.Limits.Memory
	}

	if err := os.MkdirAll(AgentSockDir, 0o700); err != nil {
		return t, err
	}

	mark := time.Now()
	op, err := r.C.CreateInstance(api.InstancesPost{
		Name:   req.Name,
		Type:   api.InstanceTypeContainer,
		Source: api.InstanceSource{Type: "copy", Source: req.Snapshot},
		InstancePut: api.InstancePut{
			Config:   config,
			Devices:  devices,
			Profiles: []string{},
		},
	})
	if err == nil {
		err = op.Wait()
	}
	if err != nil {
		return t, fmt.Errorf("copy: %w", err)
	}
	t.Copy = time.Since(mark)

	// Generalize before first boot: empty machine-id makes systemd mint a new
	// one; the firstboot marker triggers SSH host key + Docker engine-id reset.
	mark = time.Now()
	if err := r.pushFile(req.Name, "/etc/machine-id", "", 0o444); err != nil {
		return t, fmt.Errorf("generalize machine-id: %w", err)
	}
	if err := r.pushFile(req.Name, "/etc/twinbox/firstboot", "1\n", 0o644); err != nil {
		return t, fmt.Errorf("generalize marker: %w", err)
	}
	t.Generalize = time.Since(mark)

	mark = time.Now()
	if err := r.state(req.Name, "start"); err != nil {
		return t, fmt.Errorf("start: %w", err)
	}
	t.Start = time.Since(mark)

	mark = time.Now()
	if _, err := r.WaitAgent(ctx, req.Name, 30*time.Second); err != nil {
		return t, err
	}
	t.AgentReady = time.Since(mark)

	mark = time.Now()
	if err := r.copyIn(req); err != nil {
		return t, fmt.Errorf("copy-in credentials: %w", err)
	}
	t.CredsCopy = time.Since(mark)
	t.Total = time.Since(start)
	return t, nil
}

func (r *Runner) effective(c HarnessCred) Strategy {
	if c.Strategy == DirMountRW && !r.IdmapMounts {
		return CopyInWriteback
	}
	return c.Strategy
}

// copyIn pushes vault files for copy_in_writeback harnesses. The Incus file
// API translates ownership into the sandbox's (isolated) idmap.
func (r *Runner) copyIn(req CloneReq) error {
	for _, c := range req.Creds {
		if r.effective(c) != CopyInWriteback {
			continue
		}
		src, err := r.Vault.Ensure(req.Owner, c.Harness)
		if err != nil {
			return err
		}
		dir := AuthMountRoot + "/" + c.Harness
		for _, d := range []string{"/opt/twinbox", AuthMountRoot, dir} {
			_ = r.C.CreateInstanceFile(req.Name, d, incus.InstanceFileArgs{Type: "directory", Mode: 0o700, UID: vault.SandboxUID, GID: vault.SandboxUID})
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			f, err := os.Open(filepath.Join(src, e.Name()))
			if err != nil {
				return err
			}
			err = r.C.CreateInstanceFile(req.Name, dir+"/"+e.Name(), incus.InstanceFileArgs{
				Content: f, Type: "file", Mode: 0o600, UID: vault.SandboxUID, GID: vault.SandboxUID, WriteMode: "overwrite",
			})
			f.Close()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// WriteBack pulls copy_in_writeback credential files from a sandbox into the
// owner's vault (call before Stop/Delete). Last writer wins.
func (r *Runner) WriteBack(name, owner string, creds []HarnessCred) (int, error) {
	n := 0
	for _, c := range creds {
		if r.effective(c) != CopyInWriteback {
			continue
		}
		dir := AuthMountRoot + "/" + c.Harness
		_, resp, err := r.C.GetInstanceFile(name, dir)
		if err != nil {
			return n, err
		}
		for _, entry := range resp.Entries {
			rc, fresp, err := r.C.GetInstanceFile(name, dir+"/"+entry)
			if err != nil || fresp.Type != "file" {
				if rc != nil {
					rc.Close()
				}
				continue
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return n, err
			}
			if err := r.Vault.WriteFile(owner, c.Harness, entry, data); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func (r *Runner) checkHeadroom() error {
	res, err := r.C.GetStoragePoolResources(r.Pool)
	if err != nil {
		return err
	}
	if res.Space.Total == 0 {
		return nil
	}
	free := float64(res.Space.Total-res.Space.Used) / float64(res.Space.Total)
	if free < r.MinFreeFraction {
		return fmt.Errorf("storage pool %s has %.0f%% free, below the %.0f%% headroom", r.Pool, free*100, r.MinFreeFraction*100)
	}
	return nil
}

// AgentSocket is the host Unix socket for a sandbox's agent.
func AgentSocket(name string) string { return filepath.Join(AgentSockDir, name+".sock") }

// AgentHealth is what the PoC agent reports.
type AgentHealth struct {
	OK        bool   `json:"ok"`
	Hostname  string `json:"hostname"`
	MachineID string `json:"machine_id"`
	BootID    string `json:"boot_id"`
	AgentUpMS int64  `json:"agent_up_ms"`
}

// WaitAgent polls the agent over its host Unix socket until it answers.
func (r *Runner) WaitAgent(ctx context.Context, name string, timeout time.Duration) (AgentHealth, error) {
	sock := AgentSocket(name)
	client := &http.Client{
		Timeout: time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}},
	}
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://agent/healthz")
		if err == nil {
			var h AgentHealth
			err = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if err == nil && h.OK {
				return h, nil
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return AgentHealth{}, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return AgentHealth{}, fmt.Errorf("agent %s not ready after %s: %v", name, timeout, last)
}

// ---------------------------------------------------------------------------
// Lifecycle & exec

func (r *Runner) Delete(name string) error {
	_ = r.state(name, "stop")
	op, err := r.C.DeleteInstance(name)
	if err != nil {
		return err
	}
	return op.Wait()
}

// Exists reports whether an instance exists.
func (r *Runner) Exists(name string) bool {
	_, _, err := r.C.GetInstance(name)
	return err == nil
}

func (r *Runner) state(name, action string) error {
	op, err := r.C.UpdateInstanceState(name, api.InstanceStatePut{Action: action, Timeout: 30, Force: action == "stop"}, "")
	if err != nil {
		return err
	}
	return op.Wait()
}

// ExecResult is a finished command.
type ExecResult struct {
	Stdout, Stderr string
	Exit           int
}

// Exec runs a command (as uid) and waits for it.
func (r *Runner) Exec(name string, uid uint32, env map[string]string, cmd ...string) (ExecResult, error) {
	var stdout, stderr bytes.Buffer
	done := make(chan bool)
	if env == nil {
		env = map[string]string{}
	}
	if _, ok := env["HOME"]; !ok {
		if uid == 0 {
			env["HOME"] = "/root"
		} else {
			env["HOME"] = "/home/dev"
		}
	}
	env["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	op, err := r.C.ExecInstance(name, api.InstanceExecPost{
		Command:     cmd,
		WaitForWS:   true,
		Environment: env,
		User:        uid,
		Group:       uid,
	}, &incus.InstanceExecArgs{Stdin: bytes.NewReader(nil), Stdout: &stdout, Stderr: &stderr, DataDone: done})
	if err != nil {
		return ExecResult{}, err
	}
	if err := op.Wait(); err != nil {
		return ExecResult{}, err
	}
	<-done
	code := -1
	if v, ok := op.Get().Metadata["return"].(float64); ok {
		code = int(v)
	}
	return ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), Exit: code}, nil
}

// Sh runs a shell snippet as root.
func (r *Runner) Sh(name, script string) (ExecResult, error) {
	return r.Exec(name, 0, nil, "sh", "-c", script)
}

func (r *Runner) pushFile(name, path, content string, mode int) error {
	_ = r.C.CreateInstanceFile(name, filepath.Dir(path), incus.InstanceFileArgs{Type: "directory", Mode: 0o755})
	return r.C.CreateInstanceFile(name, path, incus.InstanceFileArgs{
		Content:   strings.NewReader(content),
		Mode:      mode,
		Type:      "file",
		WriteMode: "overwrite",
	})
}

// Config returns an instance's expanded config (e.g. volatile.idmap.base).
func (r *Runner) Config(name string) (map[string]string, error) {
	inst, _, err := r.C.GetInstance(name)
	if err != nil {
		return nil, err
	}
	return inst.ExpandedConfig, nil
}

// IPv4 returns the sandbox's eth0 address.
func (r *Runner) IPv4(name string) (string, error) {
	st, _, err := r.C.GetInstanceState(name)
	if err != nil {
		return "", err
	}
	if n, ok := st.Network["eth0"]; ok {
		for _, a := range n.Addresses {
			if a.Family == "inet" {
				return a.Address, nil
			}
		}
	}
	return "", errors.New("no IPv4 on eth0")
}
