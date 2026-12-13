// Package pool routes runner calls to the runner that holds an instance: the
// embedded local runner or a remote one (Milestone 5).
//
// Instances stay on the runner where they were made: an environment, its
// snapshots and the sandboxes cloned from them. The users' credential vault
// lives with the local runner. A remote runner gets a user's directory
// credentials before a sandbox starts there and gives back what changed
// when it stops, so a login that refreshed its token there is kept.
package pool

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
)

// LocalID is the ID of the embedded runner.
const LocalID = "local"

// Pool is a runner.Runner made of several.
type Pool struct {
	Local runner.Runner
	// Locate returns the ID of the runner that holds instance ref.
	Locate func(ctx context.Context, ref string) (string, error)
	Log    *slog.Logger

	mu      sync.RWMutex
	remotes map[string]runner.Runner
	// sent is the hash of the credentials last given to a remote runner,
	// by runner/owner/harness, to tell whether it changed them.
	sent map[string][32]byte
}

var _ runner.Runner = (*Pool)(nil)

// Set adds or replaces a remote runner.
func (p *Pool) Set(id string, r runner.Runner) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.remotes == nil {
		p.remotes = map[string]runner.Runner{}
	}
	p.remotes[id] = r
}

// Remove forgets a remote runner.
func (p *Pool) Remove(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.remotes, id)
}

// Get returns a runner by ID.
func (p *Pool) Get(id string) (runner.Runner, error) {
	if id == "" || id == LocalID {
		return p.Local, nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	r, ok := p.remotes[id]
	if !ok {
		return nil, fmt.Errorf("runner %s is not connected: an admin can see it on the Runners page", id)
	}
	return r, nil
}

// Remotes lists the IDs of the remote runners.
func (p *Pool) Remotes() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	ids := slices.Collect(maps.Keys(p.remotes))
	sort.Strings(ids)
	return ids
}

// at returns the runner that holds ref and its ID.
func (p *Pool) at(ctx context.Context, ref string) (runner.Runner, string, error) {
	id := LocalID
	if p.Locate != nil {
		var err error
		if id, err = p.Locate(ctx, ref); err != nil {
			return nil, "", err
		}
	}
	r, err := p.Get(id)
	return r, id, err
}

func remote(id string) bool { return id != "" && id != LocalID }

func (p *Pool) Preflight(ctx context.Context) (runner.PreflightReport, error) {
	return p.Local.Preflight(ctx)
}

func (p *Pool) Capabilities(ctx context.Context) (runner.Info, error) {
	return p.Local.Capabilities(ctx)
}

func (p *Pool) EnsureNetworkPolicy(ctx context.Context) error {
	return p.Local.EnsureNetworkPolicy(ctx)
}

// ListInstances lists the instances of every runner that answers. Callers
// must not take a missing instance of an unreachable runner as deleted.
func (p *Pool) ListInstances(ctx context.Context) ([]runner.InstanceState, error) {
	out, _, err := p.ListAll(ctx)
	return out, err
}

// ListAll lists the instances of every runner, and which remote runners did
// not answer: their instances are unknown, not gone.
func (p *Pool) ListAll(ctx context.Context) (out []runner.InstanceState, missed []string, err error) {
	out, err = p.Local.ListInstances(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range p.Remotes() {
		r, err := p.Get(id)
		if err != nil {
			missed = append(missed, id)
			continue
		}
		xs, err := r.ListInstances(ctx)
		if err != nil {
			p.log().Warn("list instances", "runner", id, "err", err)
			missed = append(missed, id)
			continue
		}
		out = append(out, xs...)
	}
	return out, missed, nil
}

func (p *Pool) CreateEnvironment(ctx context.Context, req runner.CreateEnvironmentReq) error {
	r, err := p.Get(req.Runner)
	if err != nil {
		return err
	}
	return r.CreateEnvironment(ctx, req)
}

func (p *Pool) Start(ctx context.Context, ref string) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.Start(ctx, ref)
}

func (p *Pool) Stop(ctx context.Context, ref string) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.Stop(ctx, ref)
}

func (p *Pool) Delete(ctx context.Context, ref string) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.Delete(ctx, ref)
}

func (p *Pool) Snapshot(ctx context.Context, req runner.SnapshotReq) (runner.SnapshotResult, error) {
	r, _, err := p.at(ctx, req.EnvironmentRef)
	if err != nil {
		return runner.SnapshotResult{}, err
	}
	return r.Snapshot(ctx, req)
}

func (p *Pool) DeleteSnapshot(ctx context.Context, environmentRef, label string) error {
	r, _, err := p.at(ctx, environmentRef)
	if err != nil {
		return err
	}
	return r.DeleteSnapshot(ctx, environmentRef, label)
}

func (p *Pool) Clone(ctx context.Context, req runner.CloneReq) (runner.CloneResult, error) {
	env, _, _ := strings.Cut(req.SnapshotRef, "/")
	r, id, err := p.at(ctx, env)
	if err != nil {
		return runner.CloneResult{}, err
	}
	if err := p.giveCreds(ctx, id, r, req.Owner, req.Creds); err != nil {
		return runner.CloneResult{}, err
	}
	return r.Clone(ctx, req)
}

func (p *Pool) StartSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	r, id, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	if err := p.giveCreds(ctx, id, r, owner, creds); err != nil {
		return err
	}
	return r.StartSandbox(ctx, ref, owner, creds)
}

func (p *Pool) StopSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	r, id, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	if err := r.StopSandbox(ctx, ref, owner, creds); err != nil {
		return err
	}
	return p.takeCreds(ctx, id, r, owner, creds)
}

func (p *Pool) SetSecrets(ctx context.Context, ref string, secrets []egress.Secret) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.SetSecrets(ctx, ref, secrets)
}

func (p *Pool) SetEgress(ctx context.Context, ref string, pol egress.Policy) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.SetEgress(ctx, ref, pol)
}

func (p *Pool) AttachCredentials(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	r, id, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	if err := p.giveCreds(ctx, id, r, owner, creds); err != nil {
		return err
	}
	return r.AttachCredentials(ctx, ref, owner, creds)
}

func (p *Pool) DetachCredentials(ctx context.Context, ref string) error {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return err
	}
	return r.DetachCredentials(ctx, ref)
}

func (p *Pool) WriteVaultFile(ctx context.Context, owner, harnessID, name string, data []byte) error {
	return p.Local.WriteVaultFile(ctx, owner, harnessID, name, data)
}

func (p *Pool) ReadVaultFile(ctx context.Context, owner, harnessID, name string) ([]byte, error) {
	return p.Local.ReadVaultFile(ctx, owner, harnessID, name)
}

func (p *Pool) HasVaultFile(ctx context.Context, owner, harnessID, name string) bool {
	return p.Local.HasVaultFile(ctx, owner, harnessID, name)
}

func (p *Pool) ExportVault(ctx context.Context, owner, harnessID string, names []string) (map[string][]byte, error) {
	return p.Local.ExportVault(ctx, owner, harnessID, names)
}

func (p *Pool) ImportVault(ctx context.Context, owner, harnessID string, files map[string][]byte) error {
	return p.Local.ImportVault(ctx, owner, harnessID, files)
}

// RemoveVaultHarness removes the credentials on every runner.
func (p *Pool) RemoveVaultHarness(ctx context.Context, owner, harnessID string) error {
	errs := []error{p.Local.RemoveVaultHarness(ctx, owner, harnessID)}
	for _, id := range p.Remotes() {
		if r, err := p.Get(id); err == nil {
			errs = append(errs, r.RemoveVaultHarness(ctx, owner, harnessID))
		}
		p.forget(id, owner, harnessID)
	}
	return errors.Join(errs...)
}

// WipeUserVault wipes the user's credentials on every runner.
func (p *Pool) WipeUserVault(ctx context.Context, owner string) error {
	errs := []error{p.Local.WipeUserVault(ctx, owner)}
	for _, id := range p.Remotes() {
		if r, err := p.Get(id); err == nil {
			errs = append(errs, r.WipeUserVault(ctx, owner))
		}
	}
	return errors.Join(errs...)
}

func (p *Pool) Exec(ctx context.Context, ref string, req runner.ExecReq) (runner.ExecResult, error) {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return runner.ExecResult{}, err
	}
	return r.Exec(ctx, ref, req)
}

func (p *Pool) Attach(ctx context.Context, ref string, req runner.AttachReq, stream io.ReadWriter) (int, error) {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return -1, err
	}
	return r.Attach(ctx, ref, req, stream)
}

func (p *Pool) DialAgent(ctx context.Context, ref string) (net.Conn, error) {
	r, _, err := p.at(ctx, ref)
	if err != nil {
		return nil, err
	}
	return r.DialAgent(ctx, ref)
}

// ---------------------------------------------------------------------------
// Directory credentials on remote runners

func sentKey(id, owner, h string) string { return id + "/" + owner + "/" + h }

func hashFiles(files map[string][]byte) [32]byte {
	names := slices.Sorted(maps.Keys(files))
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%d:%s%d:", len(n), n, len(files[n]))
		h.Write(files[n])
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// withDeletes marks the names that files lacks for deletion.
func withDeletes(files map[string][]byte, names []string) map[string][]byte {
	out := maps.Clone(files)
	if out == nil {
		out = map[string][]byte{}
	}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			out[n] = nil
		}
	}
	return out
}

func (p *Pool) forget(id, owner, h string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sent, sentKey(id, owner, h))
}

// giveCreds copies the owner's directory credentials to a remote runner.
func (p *Pool) giveCreds(ctx context.Context, id string, r runner.Runner, owner string, creds []harness.Harness) error {
	if !remote(id) {
		return nil
	}
	for _, h := range creds {
		if !h.UsesDir() {
			continue
		}
		names := h.LoginFiles()
		files, err := p.Local.ExportVault(ctx, owner, h.ID, names)
		if err != nil {
			return fmt.Errorf("read %s credentials: %w", h.DisplayName, err)
		}
		if err := r.ImportVault(ctx, owner, h.ID, withDeletes(files, names)); err != nil {
			return fmt.Errorf("copy %s credentials to runner %s: %w", h.DisplayName, id, err)
		}
		p.mu.Lock()
		if p.sent == nil {
			p.sent = map[string][32]byte{}
		}
		p.sent[sentKey(id, owner, h.ID)] = hashFiles(files)
		p.mu.Unlock()
	}
	return nil
}

// takeCreds copies back directory credentials that changed on a remote
// runner, such as a refreshed login.
func (p *Pool) takeCreds(ctx context.Context, id string, r runner.Runner, owner string, creds []harness.Harness) error {
	if !remote(id) {
		return nil
	}
	var errs []error
	for _, h := range creds {
		if !h.UsesDir() {
			continue
		}
		names := h.LoginFiles()
		files, err := r.ExportVault(ctx, owner, h.ID, names)
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s credentials on runner %s: %w", h.DisplayName, id, err))
			continue
		}
		got := hashFiles(files)
		p.mu.RLock()
		sent, known := p.sent[sentKey(id, owner, h.ID)]
		p.mu.RUnlock()
		if known && got == sent {
			continue // unchanged there
		}
		if !known {
			// cotd restarted since: keep the local copy if it is the same.
			local, err := p.Local.ExportVault(ctx, owner, h.ID, names)
			if err == nil && hashFiles(local) == got {
				continue
			}
		}
		if len(files) == 0 && !known {
			continue // nothing there: do not wipe the local login
		}
		if err := p.Local.ImportVault(ctx, owner, h.ID, withDeletes(files, names)); err != nil {
			errs = append(errs, fmt.Errorf("keep %s credentials from runner %s: %w", h.DisplayName, id, err))
			continue
		}
		p.mu.Lock()
		if p.sent == nil {
			p.sent = map[string][32]byte{}
		}
		p.sent[sentKey(id, owner, h.ID)] = got
		p.mu.Unlock()
	}
	return errors.Join(errs...)
}

func (p *Pool) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

