// Package fake is an in-memory runner.Runner for tests.
package fake

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/tuanna-hsp/cot/internal/agentd"
	"github.com/tuanna-hsp/cot/internal/proto"

	"github.com/tuanna-hsp/cot/internal/credscan"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
)

// Instance is a fake instance.
type Instance struct {
	Kind, Status, Owner string
	Snapshots           []string
	// Mounts are the owners whose vault dirs are attached.
	Mounts  map[string]string // harness -> owner
	Files   map[string]bool   // files present in an environment (credential scan)
	Token   string            // agent token pushed at clone time
	Egress  egress.Policy
	Secrets []egress.Secret

	agent *fakeAgent
}

type fakeAgent struct {
	sock string
	srv  *http.Server
	mgr  *agentd.Manager
}

// Runner records calls.
type Runner struct {
	mu        sync.Mutex
	Instances map[string]*Instance
	Vault     map[string][]byte // owner/harness/name -> data
	LastEnv   map[string]string

	// HarnessCommand, if set, replaces the harness command of every session
	// started in a fake sandbox (the real ones live inside the sandbox), and
	// HarnessEnv is added to its environment. Sessions run as the test's uid.
	HarnessCommand []string
	HarnessEnv     map[string]string
	// AttachHook, if set, serves Attach.
	// ExecHook, if set, serves Exec.
	ExecHook   func(ref string, req runner.ExecReq) (runner.ExecResult, error)
	AttachHook func(ctx context.Context, req runner.AttachReq, stream io.ReadWriter) (int, error)
	// Created lists the environments made, in order.
	Created []string
	// EnvironmentFiles are planted in each new environment, for the
	// credential scan.
	EnvironmentFiles []string
}

var _ runner.Runner = (*Runner)(nil)

// New returns an empty fake runner.
func New() *Runner {
	return &Runner{Instances: map[string]*Instance{}, Vault: map[string][]byte{}}
}

func (r *Runner) Preflight(context.Context) (runner.PreflightReport, error) {
	return runner.PreflightReport{IdmappedMounts: true}, nil
}
func (r *Runner) Capabilities(context.Context) (runner.Info, error) {
	return runner.Info{Name: "local", Driver: "fake", OS: "linux", Arch: "amd64"}, nil
}
func (r *Runner) EnsureNetworkPolicy(context.Context) error { return nil }

func (r *Runner) ListInstances(context.Context) ([]runner.InstanceState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []runner.InstanceState
	for ref, i := range r.Instances {
		out = append(out, runner.InstanceState{Ref: ref, Kind: i.Kind, Status: i.Status, Owner: i.Owner})
	}
	return out, nil
}

func (r *Runner) get(ref string) (*Instance, error) {
	i, ok := r.Instances[ref]
	if !ok {
		return nil, fmt.Errorf("%w: %s", runner.ErrNotFound, ref)
	}
	return i, nil
}

func (r *Runner) CreateEnvironment(_ context.Context, req runner.CreateEnvironmentReq) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := &Instance{Kind: "environment", Status: "running", Files: map[string]bool{}}
	for _, f := range r.EnvironmentFiles {
		i.Files[f] = true
	}
	r.Instances[req.Ref] = i
	r.Created = append(r.Created, req.Ref)
	return nil
}

func (r *Runner) setStatus(ref, st string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(ref)
	if err != nil {
		return err
	}
	i.Status = st
	return nil
}

func (r *Runner) Start(_ context.Context, ref string) error { return r.setStatus(ref, "running") }
func (r *Runner) Stop(_ context.Context, ref string) error {
	r.stopAgent(ref)
	return r.setStatus(ref, "stopped")
}

func (r *Runner) stopAgent(ref string) {
	r.mu.Lock()
	i, ok := r.Instances[ref]
	var a *fakeAgent
	if ok {
		a, i.agent = i.agent, nil
	}
	r.mu.Unlock()
	if a != nil {
		a.mgr.StopAll()
		_ = a.srv.Close()
		_ = os.RemoveAll(filepath.Dir(a.sock))
	}
}

// DialAgent serves an in-process cot-agent for the sandbox.
func (r *Runner) DialAgent(ctx context.Context, ref string) (net.Conn, error) {
	r.mu.Lock()
	i, err := r.get(ref)
	if err == nil && i.Status != "running" {
		err = fmt.Errorf("sandbox %s is not running", ref)
	}
	if err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if i.agent == nil {
		dir, err := os.MkdirTemp("", "fake-agent-")
		if err != nil {
			r.mu.Unlock()
			return nil, err
		}
		mgr, _ := agentd.NewManager("")
		cmd, env := r.HarnessCommand, r.HarnessEnv
		mgr.Prepare = func(req *proto.StartSessionReq) {
			if cmd != nil {
				req.Command = cmd
			}
			if req.Env == nil {
				req.Env = map[string]string{}
			}
			for k, v := range env {
				req.Env[k] = v
			}
			req.UID = uint32(os.Getuid())
			req.Cwd = dir
		}
		sock := filepath.Join(dir, "agent.sock")
		l, err := net.Listen("unix", sock)
		if err != nil {
			r.mu.Unlock()
			return nil, err
		}
		srv := &http.Server{Handler: (&agentd.Server{Manager: mgr, Token: i.Token}).Handler()}
		go func() { _ = srv.Serve(l) }()
		i.agent = &fakeAgent{sock: sock, srv: srv, mgr: mgr}
	}
	sock := i.agent.sock
	r.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, "unix", sock)
}
func (r *Runner) Delete(_ context.Context, ref string) error {
	r.stopAgent(ref)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Instances, ref)
	return nil
}

// AddEnvironmentFile plants a file in an environment for the credential scan.
func (r *Runner) AddEnvironmentFile(ref, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Instances[ref].Files[path] = true
}

func (r *Runner) Snapshot(_ context.Context, req runner.SnapshotReq) (runner.SnapshotResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(req.EnvironmentRef)
	if err != nil {
		return runner.SnapshotResult{}, err
	}
	var res runner.SnapshotResult
	var blocking []credscan.Finding
	for p := range i.Files {
		f := credscan.Finding{Path: p, Why: "test"}
		allowed := false
		for _, a := range req.AllowPaths {
			allowed = allowed || a == p
		}
		if allowed {
			res.Overridden = append(res.Overridden, f)
		} else {
			blocking = append(blocking, f)
		}
	}
	if len(blocking) > 0 {
		return runner.SnapshotResult{}, &runner.ScanError{Findings: blocking}
	}
	i.Snapshots = append(i.Snapshots, req.Label)
	res.Ref = req.EnvironmentRef + "/" + req.Label
	return res, nil
}

func (r *Runner) DeleteSnapshot(_ context.Context, ref, label string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i, ok := r.Instances[ref]; ok {
		i.Snapshots = slices.DeleteFunc(i.Snapshots, func(l string) bool { return l == label })
	}
	return nil
}

func (r *Runner) Clone(_ context.Context, req runner.CloneReq) (runner.CloneResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	env, label, _ := strings.Cut(req.SnapshotRef, "/")
	src, err := r.get(env)
	if err != nil {
		return runner.CloneResult{}, err
	}
	if !slices.Contains(src.Snapshots, label) {
		return runner.CloneResult{}, fmt.Errorf("%w: snapshot %s", runner.ErrNotFound, req.SnapshotRef)
	}
	i := &Instance{Kind: "sandbox", Status: "running", Owner: req.Owner, Mounts: map[string]string{}, Token: req.AgentToken, Egress: req.Egress}
	for _, h := range req.Creds {
		if h.Strategy == harness.DirMountRW {
			// Like the real driver: the path derives from req.Owner only.
			i.Mounts[h.ID] = req.Owner
		}
	}
	r.Instances[req.Ref] = i
	return runner.CloneResult{}, nil
}

func (r *Runner) StartSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	return r.Start(ctx, ref)
}
func (r *Runner) SetEgress(_ context.Context, ref string, p egress.Policy) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(ref)
	if err != nil {
		return err
	}
	i.Egress = p
	return nil
}

func (r *Runner) SetSecrets(_ context.Context, ref string, secrets []egress.Secret) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(ref)
	if err != nil {
		return err
	}
	i.Secrets = secrets
	return nil
}

func (r *Runner) StopSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	return r.Stop(ctx, ref)

}

func (r *Runner) AttachCredentials(_ context.Context, ref, owner string, creds []harness.Harness) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(ref)
	if err != nil {
		return err
	}
	if i.Owner != owner {
		return fmt.Errorf("refusing to attach %s's credentials to %s's sandbox", owner, i.Owner)
	}
	for _, h := range creds {
		i.Mounts[h.ID] = owner
	}
	return nil
}

func (r *Runner) DetachCredentials(_ context.Context, ref string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, err := r.get(ref)
	if err != nil {
		return err
	}
	i.Mounts = map[string]string{}
	return nil
}

func key(owner, h, name string) string { return owner + "/" + h + "/" + name }

func (r *Runner) WriteVaultFile(_ context.Context, owner, h, name string, data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Vault[key(owner, h, name)] = data
	return nil
}

func (r *Runner) ReadVaultFile(_ context.Context, owner, h, name string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.Vault[key(owner, h, name)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return d, nil
}

func (r *Runner) HasVaultFile(ctx context.Context, owner, h, name string) bool {
	_, err := r.ReadVaultFile(ctx, owner, h, name)
	return err == nil
}

func (r *Runner) RemoveVaultHarness(_ context.Context, owner, h string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.Vault {
		if strings.HasPrefix(k, owner+"/"+h+"/") {
			delete(r.Vault, k)
		}
	}
	return nil
}

func (r *Runner) ExportVault(_ context.Context, owner, h string, names []string) (map[string][]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string][]byte{}
	for _, name := range names {
		if v, ok := r.Vault[key(owner, h, name)]; ok {
			out[name] = append([]byte{}, v...)
		}
	}
	return out, nil
}

func (r *Runner) ImportVault(_ context.Context, owner, h string, files map[string][]byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, v := range files {
		if v == nil {
			delete(r.Vault, key(owner, h, name))
		} else {
			r.Vault[key(owner, h, name)] = append([]byte{}, v...)
		}
	}
	return nil
}

func (r *Runner) WipeUserVault(_ context.Context, owner string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.Vault {
		if strings.HasPrefix(k, owner+"/") {
			delete(r.Vault, k)
		}
	}
	return nil
}

// VaultKeys lists stored vault entries.
func (r *Runner) VaultKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ks []string
	for k := range r.Vault {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (r *Runner) Exec(_ context.Context, ref string, req runner.ExecReq) (runner.ExecResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.get(ref); err != nil {
		return runner.ExecResult{}, err
	}
	r.LastEnv = req.Env
	if r.ExecHook != nil {
		return r.ExecHook(ref, req)
	}
	return runner.ExecResult{Stdout: strings.Join(req.Command, " ")}, nil
}

func (r *Runner) Attach(ctx context.Context, ref string, req runner.AttachReq, stream io.ReadWriter) (int, error) {
	r.mu.Lock()
	r.LastEnv = req.Env
	hook := r.AttachHook
	r.mu.Unlock()
	if hook != nil {
		return hook(ctx, req, stream)
	}
	return 0, nil
}

// AgentSession returns a session of the agent in a sandbox, so tests can act
// as the agent's harness.
func (r *Runner) AgentSession(ref, id string) (*agentd.Session, error) {
	r.mu.Lock()
	i, ok := r.Instances[ref]
	r.mu.Unlock()
	if !ok || i.agent == nil {
		return nil, fmt.Errorf("sandbox %s has no agent", ref)
	}
	return i.agent.mgr.Get(id)
}
