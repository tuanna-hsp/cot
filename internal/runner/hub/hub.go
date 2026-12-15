// Package hub is the embedded runner of a cotd that runs no sandboxes, such
// as one in a cloud whose sandboxes all run on remote runners. It holds only
// the users' credential vault, from which cotd copies logins to the runners,
// and it keeps each file sealed with the secrets key: a cloud disk is not
// the user's own machine.
package hub

import (
	"context"
	"errors"
	"io"
	"net"
	"runtime"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/vault"
)

// Driver is the driver name runners of this kind report.
const Driver = "none"

// ErrNoSandboxes is returned for anything that needs a sandbox.
var ErrNoSandboxes = errors.New("this Cot server runs no sandboxes itself; make the environment on a runner")

// Runner is a runner.Runner with a vault and nothing else.
type Runner struct {
	Name  string
	Vault vault.Vault
	Box   seal.Box
}

var _ runner.Runner = (*Runner)(nil)

func label(owner, harnessID, name string) string {
	return "vault\x00" + owner + "\x00" + harnessID + "\x00" + name
}

func (r *Runner) Preflight(context.Context) (runner.PreflightReport, error) {
	return runner.PreflightReport{}, nil
}

func (r *Runner) Capabilities(context.Context) (runner.Info, error) {
	return runner.Info{Name: r.Name, Driver: Driver, OS: runtime.GOOS, Arch: runtime.GOARCH, Labels: []string{}}, nil
}

func (r *Runner) EnsureNetworkPolicy(context.Context) error { return nil }

func (r *Runner) ListInstances(context.Context) ([]runner.InstanceState, error) {
	return []runner.InstanceState{}, nil
}

func (r *Runner) CreateEnvironment(context.Context, runner.CreateEnvironmentReq) error {
	return ErrNoSandboxes
}
func (r *Runner) Start(context.Context, string) error  { return runner.ErrNotFound }
func (r *Runner) Stop(context.Context, string) error   { return runner.ErrNotFound }
func (r *Runner) Delete(context.Context, string) error { return runner.ErrNotFound }
func (r *Runner) Snapshot(context.Context, runner.SnapshotReq) (runner.SnapshotResult, error) {
	return runner.SnapshotResult{}, ErrNoSandboxes
}
func (r *Runner) DeleteSnapshot(context.Context, string, string) error { return runner.ErrNotFound }
func (r *Runner) Clone(context.Context, runner.CloneReq) (runner.CloneResult, error) {
	return runner.CloneResult{}, ErrNoSandboxes
}
func (r *Runner) StartSandbox(context.Context, string, string, []harness.Harness) error {
	return runner.ErrNotFound
}
func (r *Runner) SetEgress(context.Context, string, egress.Policy) error { return runner.ErrNotFound }
func (r *Runner) SetSecrets(context.Context, string, []egress.Secret) error {
	return runner.ErrNotFound
}
func (r *Runner) StopSandbox(context.Context, string, string, []harness.Harness) error {
	return runner.ErrNotFound
}
func (r *Runner) AttachCredentials(context.Context, string, string, []harness.Harness) error {
	return runner.ErrNotFound
}
func (r *Runner) DetachCredentials(context.Context, string) error { return runner.ErrNotFound }
func (r *Runner) Exec(context.Context, string, runner.ExecReq) (runner.ExecResult, error) {
	return runner.ExecResult{}, runner.ErrNotFound
}
func (r *Runner) Attach(context.Context, string, runner.AttachReq, io.ReadWriter) (int, error) {
	return 0, runner.ErrNotFound
}
func (r *Runner) DialAgent(context.Context, string) (net.Conn, error) { return nil, runner.ErrNotFound }

// --- the vault, sealed ---

func (r *Runner) seal(owner, harnessID, name string, data []byte) ([]byte, error) {
	return r.Box.Seal(label(owner, harnessID, name), string(data))
}

func (r *Runner) open(owner, harnessID, name string, sealed []byte) ([]byte, error) {
	v, err := r.Box.Open(label(owner, harnessID, name), sealed)
	return []byte(v), err
}

func (r *Runner) WriteVaultFile(_ context.Context, owner, harnessID, name string, data []byte) error {
	b, err := r.seal(owner, harnessID, name, data)
	if err != nil {
		return err
	}
	return r.Vault.WriteFile(owner, harnessID, name, b)
}

func (r *Runner) ReadVaultFile(_ context.Context, owner, harnessID, name string) ([]byte, error) {
	b, err := r.Vault.ReadFile(owner, harnessID, name)
	if err != nil {
		return nil, err
	}
	return r.open(owner, harnessID, name, b)
}

func (r *Runner) HasVaultFile(_ context.Context, owner, harnessID, name string) bool {
	return r.Vault.HasFile(owner, harnessID, name)
}

func (r *Runner) RemoveVaultHarness(_ context.Context, owner, harnessID string) error {
	return r.Vault.RemoveHarness(owner, harnessID)
}

func (r *Runner) ExportVault(_ context.Context, owner, harnessID string, names []string) (map[string][]byte, error) {
	files, err := r.Vault.Export(owner, harnessID, names)
	if err != nil {
		return nil, err
	}
	for name, b := range files {
		if files[name], err = r.open(owner, harnessID, name, b); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (r *Runner) ImportVault(_ context.Context, owner, harnessID string, files map[string][]byte) error {
	sealed := make(map[string][]byte, len(files))
	for name, b := range files {
		if b == nil {
			sealed[name] = nil // delete
			continue
		}
		s, err := r.seal(owner, harnessID, name, b)
		if err != nil {
			return err
		}
		sealed[name] = s
	}
	return r.Vault.Import(owner, harnessID, sealed)
}

func (r *Runner) WipeUserVault(_ context.Context, owner string) error {
	return r.Vault.WipeUser(owner)
}
