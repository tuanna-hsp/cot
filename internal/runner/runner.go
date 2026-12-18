// Package runner defines the seam between the control plane and compute.
//
// cotd never talks to Incus directly: every Environment, Snapshot and
// Sandbox operation goes through Runner. Milestone 1 ships one implementation,
// the embedded local Incus driver (internal/driver/incus). Remote runners
// (Milestone 5) implement the same interface over a tunnel.
//
// Callers name instances by driver reference and users by ID, never by
// filesystem path: credential paths are derived inside the runner.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/tuanna-hsp/cot/internal/credscan"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
)

// Runner is implemented by compute drivers.
type Runner interface {
	// Preflight checks host prerequisites (Incus version, a real idmapped
	// mount probe, storage driver, firewall) and configures the runner.
	Preflight(ctx context.Context) (PreflightReport, error)
	// Capabilities reports static labels and live capacity.
	Capabilities(ctx context.Context) (Info, error)
	// EnsureNetworkPolicy (re)creates the sandbox bridge, its ACL and the
	// host input guard, and lets its traffic past Docker's forward policy.
	EnsureNetworkPolicy(ctx context.Context) error
	// ListInstances reports every Cot-managed instance, to reconcile the
	// store with reality.
	ListInstances(ctx context.Context) ([]InstanceState, error)

	CreateEnvironment(ctx context.Context, req CreateEnvironmentReq) error
	Start(ctx context.Context, ref string) error
	Stop(ctx context.Context, ref string) error
	Delete(ctx context.Context, ref string) error

	// Snapshot freezes the environment, snapshots it, unfreezes it and scans
	// the snapshot on the host. A dirty snapshot is deleted and a *ScanError
	// returned.
	Snapshot(ctx context.Context, req SnapshotReq) (SnapshotResult, error)
	DeleteSnapshot(ctx context.Context, environmentRef, label string) error

	// Clone creates, generalizes and starts a Sandbox and waits for its agent.
	Clone(ctx context.Context, req CloneReq) (CloneResult, error)
	// StartSandbox starts a stopped Sandbox, waits for its agent and copies in
	// copy_in_writeback credentials.
	StartSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error
	// SetEgress changes where a Sandbox may connect. A restricted Sandbox has
	// no network card and reaches allowed hosts through the runner's egress
	// proxy; processes find it through egress.Policy.Env.
	SetEgress(ctx context.Context, ref string, p egress.Policy) error
	// SetSecrets gives a Sandbox's egress proxy the secrets that its
	// placeholders stand for (see egress.Secret). The runner keeps them in
	// memory only, so cotd sets them again after a restart.
	SetSecrets(ctx context.Context, ref string, secrets []egress.Secret) error
	// StopSandbox writes copy_in_writeback credentials back and stops.
	StopSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error

	// AttachCredentials hot-adds the owner's directory credentials.
	AttachCredentials(ctx context.Context, ref, owner string, creds []harness.Harness) error
	// DetachCredentials hot-removes all credential devices (instant revocation).
	DetachCredentials(ctx context.Context, ref string) error

	// Vault access. The runner derives every path from (owner, harness).
	WriteVaultFile(ctx context.Context, owner, harnessID, name string, data []byte) error
	ReadVaultFile(ctx context.Context, owner, harnessID, name string) ([]byte, error)
	// HasVaultFile reports whether a credential file exists.
	HasVaultFile(ctx context.Context, owner, harnessID, name string) bool
	RemoveVaultHarness(ctx context.Context, owner, harnessID string) error
	// ExportVault and ImportVault move a user's directory login between
	// runners: the named files of the harness's vault. Import deletes the
	// files whose value is nil and leaves the others.
	ExportVault(ctx context.Context, owner, harnessID string, names []string) (map[string][]byte, error)
	ImportVault(ctx context.Context, owner, harnessID string, files map[string][]byte) error
	WipeUserVault(ctx context.Context, owner string) error

	// Exec runs a short command and collects its output.
	Exec(ctx context.Context, ref string, req ExecReq) (ExecResult, error)
	// Attach runs an interactive command on a PTY wired to stream.
	Attach(ctx context.Context, ref string, req AttachReq, stream io.ReadWriter) (int, error)

	// DialAgent connects to the cot-agent HTTP API of a running Sandbox.
	DialAgent(ctx context.Context, ref string) (net.Conn, error)
}

// PreflightReport is the result of Runner.Preflight.
type PreflightReport struct {
	ServerVersion  string   `json:"server_version"`
	StorageDriver  string   `json:"storage_driver"`
	Firewall       string   `json:"firewall"`
	IdmappedMounts bool     `json:"idmapped_mounts"`
	Warnings       []string `json:"warnings,omitempty"`
}

// Info describes a runner.
type Info struct {
	Name      string            `json:"name"`
	Driver    string            `json:"driver"`
	OS        string            `json:"os"`
	Arch      string            `json:"arch"`
	Labels    []string          `json:"labels"`
	PoolUsed  uint64            `json:"pool_used"`
	PoolTotal uint64            `json:"pool_total"`
	Preflight PreflightReport   `json:"preflight"`
	Extra     map[string]string `json:"extra,omitempty"`
}

// InstanceState is one instance as the driver sees it.
type InstanceState struct {
	Ref    string `json:"ref"`
	Kind   string `json:"kind"` // environment | sandbox
	Status string `json:"status"`
	Owner  string `json:"owner,omitempty"`
}

// Limits are per-instance resource limits.
type Limits struct {
	CPU      string `json:"cpu,omitempty"`       // e.g. "2"
	Memory   string `json:"memory,omitempty"`    // e.g. "4GiB"
	DiskSize string `json:"disk_size,omitempty"` // e.g. "20GiB"
}

// CreateEnvironmentReq creates an Environment instance from a base image.
type CreateEnvironmentReq struct {
	// Runner is the ID of the runner to make it on ("" or "local": the
	// embedded one). Only the pool reads it.
	Runner string
	Ref    string
	Image  string // e.g. "debian/12" on images.linuxcontainers.org
	VM     bool
}

// SnapshotReq snapshots an Environment.
type SnapshotReq struct {
	EnvironmentRef string
	Label          string
	// AllowPaths are findings an admin chose to override.
	AllowPaths []string
}

// SnapshotResult reports a successful snapshot.
type SnapshotResult struct {
	Ref        string             `json:"ref"` // "<environment ref>/<label>"
	Overridden []credscan.Finding `json:"overridden,omitempty"`
	FreezeMS   int64              `json:"freeze_ms"`
	ScanMS     int64              `json:"scan_ms"`
}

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

// CloneReq never carries filesystem paths: only the owner and harnesses.
type CloneReq struct {
	Ref         string // new instance name
	SnapshotRef string // "<environment ref>/<label>"
	Owner       string
	Creds       []harness.Harness
	Limits      Limits
	Egress      egress.Policy
	// AgentToken is written to proto.AgentTokenPath (root-only) before the
	// first boot. It must never be placed in instance config, which the
	// guest can read through /dev/incus.
	AgentToken string
}

// CloneResult reports clone latency.
type CloneResult struct {
	TotalMS int64 `json:"total_ms"`
}

// ExecReq is a non-interactive command.
type ExecReq struct {
	Command []string
	UID     uint32
	Env     map[string]string
	Cwd     string
	Stdin   string // file contents go here: arguments are visible to others
}

// ExecResult is a finished command.
type ExecResult struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
}

// AttachReq is an interactive PTY command.
type AttachReq struct {
	Command []string
	UID     uint32
	Env     map[string]string
	Cwd     string
	Width   int
	Height  int
	// Resize delivers terminal size changes while attached (may be nil).
	Resize <-chan WindowSize `json:"-"`
}

// WindowSize is a terminal size in cells.
type WindowSize struct {
	Width  int `json:"cols"`
	Height int `json:"rows"`
}

// ErrNotFound is returned for missing instances.
var ErrNotFound = errors.New("instance not found")
