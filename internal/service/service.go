// Package service implements cotd's use cases. Every exported method
// takes the acting user, checks authz.Can first, and records security-relevant
// changes in the audit log. The API layer is a thin transport over it.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/github"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/keycheck"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/pool"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/store"
)

// ErrInvalid marks bad client input.
var ErrInvalid = errors.New("invalid request")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Defaults are applied to new users and sandboxes.
type Defaults struct {
	Limits     runner.Limits
	MaxRunning int
	// IdleTimeout pauses a session's sandbox after this long without
	// activity; 0 disables it.
	IdleTimeout time.Duration
}

// Service is the control plane core.
type Service struct {
	Store     *store.Store
	Runner    runner.Runner
	RunnerID  string
	Harnesses harness.Registry
	Audit     *audit.Log
	Defaults  Defaults
	Log       *slog.Logger
	GitHub    github.Client
	Keys      keycheck.Checker // asks OpenAI and Google about their keys
	Secrets   seal.Box
	// Pool, if set, is Runner too and holds the remote runners.
	Pool *pool.Pool
	// RunnerDial connects to remote runners (default: the host's network).
	RunnerDial remote.Dialer
	// PublicURL is cotd's address in the tailnet, once it has joined.
	PublicURL func() string
	// HooksURL is where GitHub and Slack reach cotd's /hooks/, if anywhere.
	HooksURL func() string
	// Previews lends the ports that sessions' web apps are shown on; nil if
	// previews are turned off.
	Previews PreviewPorts
	// NoSandboxes is set when the embedded runner runs no sandboxes (package
	// hub): every environment is on a remote runner.
	NoSandboxes bool
	// SlackAPI replaces https://slack.com/api in tests.
	SlackAPI string
	// BaseImage is what builds start from (default DefaultBaseImage).
	BaseImage string
	// Version is cotd's release, such as v0.1.0 ("dev" when built from source).
	Version string
	// Updater installs a release on this box and restarts cotd; nil if cotd
	// cannot. ReleasesAPI replaces GitHub's API in tests.
	Updater     func(ctx context.Context, version string) error
	ReleasesAPI string
	updates     updates
	prChecks    prChecks

	liveOnce    sync.Once
	live        *live
	runnersOnce sync.Once
	runners     *runnerConns
}

func (s *Service) environmentRes(t *store.Environment) authz.Resource {
	return authz.Resource{Maintainers: t.Maintainers}
}

// ---------------------------------------------------------------------------
// Bootstrap & runners

// Bootstrap creates the first admin if there are no users yet.
func (s *Service) Bootstrap(ctx context.Context, id string, unixUID int) error {
	n, err := s.Store.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	if err := ident.Check("user id", id); err != nil {
		return err
	}
	u := &store.User{ID: id, Role: store.RoleAdmin, UnixUID: &unixUID, MaxRunningSandboxes: s.Defaults.MaxRunning}
	if err := s.Store.CreateUser(ctx, u); err != nil {
		return err
	}
	s.Audit.Record(ctx, "system", "user.bootstrap", "user", id, map[string]any{"unix_uid": unixUID})
	return nil
}

// RegisterRunner records the embedded runner's capabilities.
func (s *Service) RegisterRunner(ctx context.Context) error {
	if s.NoSandboxes {
		// Nothing to offer: it is not listed, so no one picks it.
		return nil
	}
	info, err := s.Runner.Capabilities(ctx)
	if err != nil {
		return err
	}
	labels, _ := json.Marshal(info.Labels)
	capacity, _ := json.Marshal(map[string]any{"pool_used": info.PoolUsed, "pool_total": info.PoolTotal, "preflight": info.Preflight})
	return s.Store.UpsertRunner(ctx, &store.Runner{
		ID: s.RunnerID, Name: info.Name, Mode: "embedded", Driver: info.Driver, OS: info.OS, Arch: info.Arch,
		LabelsJSON: string(labels), Status: "online", Capacity: string(capacity),
	})
}

// ListRunners refreshes and lists runners.
func (s *Service) ListRunners(ctx context.Context, actor *store.User) ([]*store.Runner, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := s.RegisterRunner(ctx); err != nil {
		s.Log.Warn("runner refresh failed", "err", err)
	}
	rs, err := s.Store.ListRunners(ctx)
	if s.NoSandboxes {
		// Left from when this machine ran sandboxes.
		rs = slices.DeleteFunc(rs, func(r *store.Runner) bool { return r.Mode != store.RunnerRemote })
	}
	if err != nil || actor.Role == store.RoleAdmin {
		return rs, err
	}
	// Members see the runners they may use, without how they are set up.
	out := []*store.Runner{}
	for _, r := range rs {
		if r.Allows(actor.ID) {
			r.Addr, r.Users = "", nil
			out = append(out, r)
		}
	}
	return out, nil
}

// Reconcile aligns sandbox and environment statuses with the runner after a
// restart.
func (s *Service) Reconcile(ctx context.Context) error {
	var insts []runner.InstanceState
	var missed []string
	var err error
	if s.Pool != nil {
		insts, missed, err = s.Pool.ListAll(ctx)
	} else {
		insts, err = s.Runner.ListInstances(ctx)
	}
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, i := range insts {
		seen[i.Ref] = i.Status
	}
	// An offline runner's instances are not missing, only out of reach.
	away := map[string]bool{}
	if rs, err := s.Store.ListRunners(ctx); err == nil {
		for _, r := range rs {
			away[r.ID] = r.Mode == store.RunnerRemote && r.Status != store.RunnerOnline
		}
	}
	for _, id := range missed {
		away[id] = true
	}
	sbxs, err := s.Store.ListSandboxes(ctx, "")
	if err != nil {
		return err
	}
	for _, x := range sbxs {
		if away[x.RunnerID] {
			continue
		}
		st, ok := seen[x.DriverRef]
		if x.Managed {
			// cotd stopped between creating a sandbox and its session.
			if es, err := s.Store.ListSessions(ctx, x.ID); err == nil && len(es) == 0 {
				s.discardSandbox(ctx, x)
				continue
			}
		}
		switch {
		case !ok:
			if x.Status != store.SandboxError {
				_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxError, "instance missing on runner")
			}
		case x.Status == store.SandboxProvisioning:
			_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxError, "provisioning interrupted; delete and clone again")
		case st == "running" && x.Status != store.SandboxRunning && x.Status != store.SandboxError:
			_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxRunning, "")
		case st == "stopped" && x.Status == store.SandboxRunning:
			_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxStopped, "")
		}
		if ok && st == "running" {
			s.resumePumps(ctx, x)
		} else {
			s.endSessions(ctx, x, "Session ended: the sandbox is not running")
		}
	}
	// Builds that were interrupted, and instances that no build owns, such
	// as environments from before they were built: a ref no row names goes
	// to this machine's runner.
	builds, err := s.Store.ListBuilds(ctx, "", "")
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, b := range builds {
		if away[b.RunnerID] {
			known[b.DriverRef] = true
			continue
		}
		if _, ok := seen[b.DriverRef]; !ok || b.Status != store.BuildReady {
			s.deleteBuild(ctx, b)
			continue
		}
		known[b.DriverRef] = true
	}
	for _, i := range insts {
		if i.Kind == "environment" && !known[i.Ref] && (strings.HasPrefix(i.Ref, "env-") || strings.HasPrefix(i.Ref, "bld-")) {
			if err := s.Runner.Delete(ctx, i.Ref); err != nil && !errors.Is(err, runner.ErrNotFound) {
				s.Log.Warn("delete leftover environment instance", "ref", i.Ref, "err", err)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Users

// AddUserReq creates a user.
type AddUserReq struct {
	ID             string `json:"id"`
	Role           string `json:"role"`
	UnixUID        *int   `json:"unix_uid,omitempty"`
	TailscaleLogin string `json:"tailscale_login,omitempty"`
	SignInEmail    string `json:"signin_email,omitempty"`
	DisplayName    string `json:"display_name,omitempty"`
	GitName        string `json:"git_name,omitempty"`
	GitEmail       string `json:"git_email,omitempty"`
	MaxRunning     int    `json:"max_running_sandboxes,omitempty"`
}

// AddUser allowlists a teammate (admin only).
func (s *Service) AddUser(ctx context.Context, actor *store.User, req AddUserReq) (*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := ident.Check("user id", req.ID); err != nil {
		return nil, invalid("%v", err)
	}
	if req.Role == "" {
		req.Role = store.RoleMember
	}
	if req.Role != store.RoleAdmin && req.Role != store.RoleMember {
		return nil, invalid("role must be admin or member")
	}
	login, err := tailscaleLogin(req.TailscaleLogin)
	if err != nil {
		return nil, err
	}
	req.TailscaleLogin = login
	if req.SignInEmail, err = signInEmail(req.SignInEmail); err != nil {
		return nil, err
	}
	if req.UnixUID == nil && req.TailscaleLogin == "" && req.SignInEmail == "" {
		return nil, invalid("give a Unix uid, a Tailscale login or a sign-in email so the user can sign in")
	}
	if req.MaxRunning <= 0 {
		req.MaxRunning = s.Defaults.MaxRunning
	}
	u := &store.User{ID: req.ID, Role: req.Role, UnixUID: req.UnixUID, TailscaleLogin: req.TailscaleLogin, SignInEmail: req.SignInEmail,
		DisplayName: req.DisplayName, GitName: req.GitName, GitEmail: req.GitEmail, MaxRunningSandboxes: req.MaxRunning}
	if err := s.Store.CreateUser(ctx, u); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "user.add", "user", u.ID, map[string]any{"role": u.Role, "unix_uid": u.UnixUID, "tailscale_login": u.TailscaleLogin, "signin_email": u.SignInEmail})
	return u, nil
}

// ListUsers lists users (admin only).
func (s *Service) ListUsers(ctx context.Context, actor *store.User) ([]*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListUsers(ctx)
}

// SetRole changes a user's role (admin only).
func (s *Service) SetRole(ctx context.Context, actor *store.User, id, role string) (*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	if role != store.RoleAdmin && role != store.RoleMember {
		return nil, invalid("role must be admin or member")
	}
	u, err := s.Store.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Role == store.RoleAdmin && role != store.RoleAdmin {
		if err := s.ensureOtherAdmin(ctx); err != nil {
			return nil, err
		}
	}
	old := u.Role
	u.Role = role
	if err := s.Store.UpdateUser(ctx, u); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "user.set_role", "user", id, map[string]any{"from": old, "to": role})
	return u, nil
}

// tailscaleLogin checks a login and writes it the way it is looked up.
func tailscaleLogin(login string) (string, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	if login != "" && (!strings.Contains(login, "@") || strings.ContainsAny(login, " \t\n,")) {
		return "", invalid("%q is not a Tailscale login; it looks like an email address, such as alice@example.com or alice@github", login)
	}
	return login, nil
}

// SetTailscaleLogin sets who a user is in the tailnet, or removes it with ""
// (admin only).
func (s *Service) SetTailscaleLogin(ctx context.Context, actor *store.User, id, login string) (*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	login, err := tailscaleLogin(login)
	if err != nil {
		return nil, err
	}
	u, err := s.Store.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Status != store.UserActive {
		return nil, invalid("user %s is not active", id)
	}
	if login == "" && u.UnixUID == nil && u.SignInEmail == "" {
		return nil, invalid("%s has no other way to sign in, so they could not any more; offboard them instead", id)
	}
	old := u.TailscaleLogin
	u.TailscaleLogin = login
	if err := s.Store.UpdateUser(ctx, u); errors.Is(err, store.ErrConflict) {
		return nil, invalid("%s already belongs to another user", login)
	} else if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "user.set_tailscale_login", "user", id, map[string]any{"from": old, "to": login})
	return u, nil
}

// signInEmail checks a sign-in email and writes it the way it is looked up.
func signInEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", nil
	}
	at := strings.LastIndex(email, "@")
	if at < 1 || at == len(email)-1 || !strings.Contains(email[at:], ".") || strings.ContainsAny(email, " \t\n,<>") || len(email) > 254 {
		return "", invalid("%q is not an email address, such as alice@example.com", email)
	}
	return email, nil
}

// SetSignInEmail sets the Google account email a user signs in with outside
// the tailnet, or removes it with "" (admin only). Their browser sessions
// end either way.
func (s *Service) SetSignInEmail(ctx context.Context, actor *store.User, id, email string) (*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	email, err := signInEmail(email)
	if err != nil {
		return nil, err
	}
	u, err := s.Store.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Status != store.UserActive {
		return nil, invalid("user %s is not active", id)
	}
	if email == "" && u.UnixUID == nil && u.TailscaleLogin == "" {
		return nil, invalid("%s has no other way to sign in, so they could not any more; offboard them instead", id)
	}
	old := u.SignInEmail
	u.SignInEmail = email
	if err := s.Store.UpdateUser(ctx, u); errors.Is(err, store.ErrConflict) {
		return nil, invalid("%s already belongs to another user", email)
	} else if err != nil {
		return nil, err
	}
	if old != email {
		if err := s.Store.DeleteUserWebSessions(ctx, id); err != nil {
			return nil, err
		}
	}
	s.Audit.Record(ctx, actor.ID, "user.set_signin_email", "user", id, map[string]any{"from": old, "to": email})
	return u, nil
}

func (s *Service) ensureOtherAdmin(ctx context.Context) error {
	n, err := s.Store.CountActiveAdmins(ctx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return invalid("this is the last active admin")
	}
	return nil
}

// OffboardResult reports what offboarding did.
type OffboardResult struct {
	User               string   `json:"user"`
	SandboxesDestroyed []string `json:"sandboxes_destroyed"`
	Errors             []string `json:"errors,omitempty"`
}

// RemoveUser offboards a user (FR-4.7): access is revoked first, then
// credentials are hot-detached from their running sandboxes, the sandboxes
// destroyed, the vault and auth connections wiped. Environments they solely
// maintain must be reassigned first.
func (s *Service) RemoveUser(ctx context.Context, actor *store.User, id string) (*OffboardResult, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	u, err := s.Store.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Status == store.UserRemoved {
		return nil, invalid("user %s is already removed", id)
	}
	if u.Role == store.RoleAdmin {
		if err := s.ensureOtherAdmin(ctx); err != nil {
			return nil, err
		}
	}
	sole, err := s.Store.SoleMaintainedEnvironments(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(sole) > 0 {
		return nil, invalid("%s is the only maintainer of %s: add another maintainer first", id, strings.Join(sole, ", "))
	}

	// 1. Revoke access immediately, and free the identities for reuse.
	u.Status = store.UserRemoved
	u.UnixUID, u.TailscaleLogin, u.SignInEmail = nil, "", ""
	if err := s.Store.UpdateUser(ctx, u); err != nil {
		return nil, err
	}
	if err := s.Store.DeleteUserWebSessions(ctx, id); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "user.offboard.start", "user", id, nil)
	res := &OffboardResult{User: id, SandboxesDestroyed: []string{}}

	// 2. Detach credentials everywhere first (instant revocation), then destroy.
	sbxs, err := s.Store.ListSandboxes(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, x := range sbxs {
		s.endSessions(ctx, x, "Session ended: the owner was removed")
		if err := s.Runner.DetachCredentials(ctx, x.DriverRef); err != nil && !errors.Is(err, runner.ErrNotFound) {
			res.Errors = append(res.Errors, fmt.Sprintf("detach %s: %v", x.Name, err))
		}
	}
	for _, x := range sbxs {
		if err := s.Runner.Delete(ctx, x.DriverRef); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("delete %s: %v", x.Name, err))
			continue
		}
		_ = s.Store.DeleteSandbox(ctx, x.ID)
		res.SandboxesDestroyed = append(res.SandboxesDestroyed, x.Name)
	}
	// 3. Wipe credentials.
	if err := s.Runner.WipeUserVault(ctx, id); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("wipe vault: %v", err))
	}
	_ = s.Store.DeleteAuthConnections(ctx, id)
	if err := s.Store.DeletePersonalSecrets(ctx, id); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("delete secrets: %v", err))
	}
	if err := s.Store.DeletePersonalSkills(ctx, id); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("delete skills: %v", err))
	}
	if err := s.Store.DeleteUserAutomations(ctx, id); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("delete automations: %v", err))
	}
	if err := s.Store.DeletePersonalMCPServers(ctx, id); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("delete MCP servers: %v", err))
	}
	envs, _ := s.Store.ListEnvironments(ctx)
	for _, t := range envs {
		_ = s.Store.RemoveMaintainer(ctx, t.ID, id)
	}
	s.Audit.Record(ctx, actor.ID, "user.offboard.done", "user", id, map[string]any{"sandboxes": res.SandboxesDestroyed, "errors": res.Errors})
	return res, nil
}

// ---------------------------------------------------------------------------
// Sandboxes

// CloneReq makes a sandbox from an environment.
type CloneReq struct {
	Name        string        `json:"name,omitempty"`
	Environment string        `json:"environment"`
	Limits      runner.Limits `json:"limits,omitempty"`
	// Agent is the ID of an agent to install in the environment's build if
	// it lacks it.
	Agent string `json:"agent,omitempty"`
	// Runner is the name or ID of the runner to use; "" lets Cot pick.
	Runner string `json:"runner,omitempty"`

	managed bool // owned by a session
}

func (s *Service) dirHarnesses() []harness.Harness {
	var out []harness.Harness
	for _, h := range s.Harnesses.List() {
		if h.UsesDir() {
			out = append(out, h)
		}
	}
	return out
}

// CreateSandbox makes a sandbox owned by actor and clones it from its
// environment's build, building that first if needed.
func (s *Service) CreateSandbox(ctx context.Context, actor *store.User, req CloneReq) (*store.Sandbox, error) {
	x, err := s.newSandbox(ctx, actor, req)
	if err != nil {
		return nil, err
	}
	if err := s.provision(ctx, actor, x, req.Agent, func(string) {}); err != nil {
		return nil, err
	}
	return s.Store.GetSandbox(ctx, actor.ID, x.Name)
}

// newSandbox records a sandbox that provision then clones.
func (s *Service) newSandbox(ctx context.Context, actor *store.User, req CloneReq) (*store.Sandbox, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	if req.Environment == "" {
		req.Environment = DefaultEnvironment
	}
	t, err := s.Store.GetEnvironmentByName(ctx, req.Environment)
	if err != nil {
		return nil, fmt.Errorf("environment %q: %w", req.Environment, err)
	}
	if req.Name == "" {
		req.Name = t.Name + "-" + ident.Random(2)
	}
	if err := ident.Check("sandbox name", req.Name); err != nil {
		return nil, invalid("%v", err)
	}
	lim := s.Defaults.Limits
	if req.Limits.CPU != "" {
		lim.CPU = req.Limits.CPU
	}
	if req.Limits.Memory != "" {
		lim.Memory = req.Limits.Memory
	}
	if req.Limits.DiskSize != "" {
		lim.DiskSize = req.Limits.DiskSize
	}
	limJSON, _ := json.Marshal(lim)
	runnerID, err := s.placeSandbox(ctx, actor, t, req.Agent, req.Runner)
	if err != nil {
		return nil, err
	}
	x := &store.Sandbox{ID: ident.Random(8), EnvironmentID: t.ID, Environment: t.Name, RunnerID: runnerID, OwnerUserID: actor.ID, Name: req.Name,
		DriverRef: "sbx-" + ident.Random(6), Status: store.SandboxProvisioning, LimitsJSON: string(limJSON), Managed: req.managed}
	if err := s.Store.CreateSandbox(ctx, x, actor.MaxRunningSandboxes); err != nil {
		return nil, err
	}
	return x, nil
}

// provision clones a recorded sandbox from its environment's build on its
// runner, with agent agentID in it, and starts it. say reports progress. On
// failure the sandbox is marked as broken.
func (s *Service) provision(ctx context.Context, actor *store.User, x *store.Sandbox, agentID string, say func(string)) (err error) {
	defer func() {
		if err != nil {
			_ = s.Store.SetSandboxStatus(context.WithoutCancel(ctx), x.ID, store.SandboxError, err.Error())
		}
	}()
	t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID)
	if err != nil {
		return fmt.Errorf("the environment of this session is gone: %w", err)
	}
	var h harness.Harness
	if agentID != "" {
		if h, err = s.agentHarness(agentID); err != nil {
			return err
		}
	}
	token := randomToken()
	if err := s.Store.SetSandboxAgentToken(ctx, x.ID, token); err != nil {
		return err
	}
	lim := s.Defaults.Limits
	_ = json.Unmarshal([]byte(x.LimitsJSON), &lim)
	pol := s.egressOf(t)
	err = s.withBuild(ctx, t, x.RunnerID, h, say, func(b *store.Build) error {
		if err := s.Store.SetSandboxBuild(ctx, x.ID, b.ID, b.RunnerID); err != nil {
			return err
		}
		x.BuildID = b.ID
		s.Audit.Record(ctx, actor.ID, "sandbox.create", "sandbox", actor.ID+"/"+x.Name, map[string]any{"environment": t.Name, "build": b.ID, "ref": x.DriverRef})
		_, err := s.Runner.Clone(ctx, runner.CloneReq{Ref: x.DriverRef, SnapshotRef: b.DriverRef + "/" + b.Snapshot, Owner: actor.ID,
			Creds: s.dirHarnesses(), Limits: lim, Egress: pol, AgentToken: token})
		if err != nil {
			return fmt.Errorf("clone: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.recordEgress(ctx, x, pol); err != nil {
		return err
	}
	x.Status = store.SandboxRunning
	return s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxRunning, "")
}

// placeSandbox picks the runner for a new sandbox of environment t with
// agent agentID: the one asked for, else one that actor may use and that has
// a build with the agent, else one with a build, else the least busy.
func (s *Service) placeSandbox(ctx context.Context, actor *store.User, t *store.Environment, agentID, want string) (string, error) {
	if want != "" {
		r, err := s.usableRunner(ctx, actor, want)
		if err != nil {
			return "", err
		}
		return r.ID, nil
	}
	rs, err := s.Store.ListRunners(ctx)
	if err != nil {
		return "", err
	}
	builds, err := s.Store.ListBuilds(ctx, t.ID, "")
	if err != nil {
		return "", err
	}
	xs, err := s.Store.ListSandboxes(ctx, "")
	if err != nil {
		return "", err
	}
	busy := map[string]int{}
	for _, x := range xs {
		if x.Status == store.SandboxRunning || x.Status == store.SandboxProvisioning {
			busy[x.RunnerID]++
		}
	}
	if h, err := s.Harnesses.Get(agentID); err != nil || !h.Installable() {
		agentID = ""
	}
	key := buildKey(t)
	score := func(id string) int {
		best := 0
		for _, b := range builds {
			if b.RunnerID != id || b.Key != key || b.Status != store.BuildReady {
				continue
			}
			best = max(best, 1)
			if agentID == "" || agentFresh(b, agentID) {
				best = 2
			}
		}
		return best
	}
	pick, pickScore := "", -1
	for _, r := range rs {
		local := r.Mode != store.RunnerRemote
		if local && (s.NoSandboxes || r.ID != s.RunnerID) || !local && (r.Status != store.RunnerOnline || !r.Allows(actor.ID)) {
			continue
		}
		sc := score(r.ID)
		if pick == "" || sc > pickScore || sc == pickScore && busy[r.ID] < busy[pick] {
			pick, pickScore = r.ID, sc
		}
	}
	if pick == "" {
		return "", invalid("this Cot server runs no sandboxes itself, and no runner open to you is online; an admin adds one under Settings → Runners")
	}
	return pick, nil
}

// ListSandboxes lists the actor's own sandboxes.
func (s *Service) ListSandboxes(ctx context.Context, actor *store.User) ([]*store.Sandbox, error) {
	if err := authz.Can(actor, authz.SelfRead, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListSandboxes(ctx, actor.ID)
}

// ownSandbox looks up a sandbox among the actor's own; other users'
// sandboxes are indistinguishable from missing ones.
func (s *Service) ownSandbox(ctx context.Context, actor *store.User, name string) (*store.Sandbox, error) {
	if actor == nil {
		return nil, authz.Can(nil, authz.SandboxControl, authz.Resource{})
	}
	x, err := s.Store.GetSandbox(ctx, actor.ID, name)
	if err != nil {
		return nil, err
	}
	if err := authz.Can(actor, authz.SandboxControl, authz.Resource{Owner: x.OwnerUserID}); err != nil {
		return nil, err
	}
	return x, nil
}

// GetSandbox returns one of the actor's sandboxes.
func (s *Service) GetSandbox(ctx context.Context, actor *store.User, name string) (*store.Sandbox, error) {
	return s.ownSandbox(ctx, actor, name)
}

// SetSandboxRunning starts or stops a sandbox.
func (s *Service) SetSandboxRunning(ctx context.Context, actor *store.User, name string, run bool) (*store.Sandbox, error) {
	x, err := s.ownSandbox(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if run {
		if x.Status != store.SandboxRunning {
			n, err := s.Store.CountRunning(ctx, actor.ID)
			if err != nil {
				return nil, err
			}
			if actor.MaxRunningSandboxes > 0 && n >= actor.MaxRunningSandboxes {
				return nil, fmt.Errorf("%w: %d of %d running sandboxes in use", store.ErrQuota, n, actor.MaxRunningSandboxes)
			}
		}
		_ = s.Store.SetSandboxWork(ctx, x.ID, "")
		if x.Status == store.SandboxStopped {
			if err := s.applyEgress(ctx, x); err != nil {
				return nil, err
			}
		}
		err = s.Runner.StartSandbox(ctx, x.DriverRef, actor.ID, s.dirHarnesses())
	} else {
		s.rememberWork(ctx, x)
		s.endSessions(ctx, x, "Session ended: the sandbox was stopped")
		err = s.Runner.StopSandbox(ctx, x.DriverRef, actor.ID, s.dirHarnesses())
	}
	if err != nil {
		return nil, err
	}
	st := store.SandboxStopped
	if run {
		st = store.SandboxRunning
	}
	_ = s.Store.SetSandboxStatus(ctx, x.ID, st, "")
	return s.Store.GetSandbox(ctx, actor.ID, name)
}

// DeleteSandbox destroys a sandbox.
func (s *Service) DeleteSandbox(ctx context.Context, actor *store.User, name string) error {
	x, err := s.ownSandbox(ctx, actor, name)
	if err != nil {
		return err
	}
	s.endSessions(ctx, x, "Session ended: the sandbox was deleted")
	if x.Status == store.SandboxRunning {
		// Keep refreshed copy_in_writeback credentials.
		_ = s.Runner.StopSandbox(ctx, x.DriverRef, actor.ID, s.dirHarnesses())
	}
	if err := s.Runner.Delete(ctx, x.DriverRef); err != nil {
		return err
	}
	if err := s.Store.DeleteSandbox(ctx, x.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "sandbox.delete", "sandbox", actor.ID+"/"+name, nil)
	return nil
}

// ShellReq configures an interactive terminal.
type ShellReq struct {
	Root    bool
	Width   int
	Height  int
	Command []string
	Resize  <-chan runner.WindowSize
}

// loginShell becomes the best shell of the sandbox.
const loginShell = `if command -v bash >/dev/null; then exec bash -l; else exec sh -l; fi`

func attachReq(req ShellReq, env map[string]string) runner.AttachReq {
	uid := uint32(1000)
	cwd := "/home/dev"
	if req.Root {
		uid, cwd = 0, "/root"
	}
	cmd := req.Command
	if len(cmd) == 0 {
		cmd = []string{"sh", "-c", loginShell}
	}
	return runner.AttachReq{Command: cmd, UID: uid, Env: env, Cwd: cwd, Width: req.Width, Height: req.Height, Resize: req.Resize}
}

// sandboxEnv builds the owner's in-memory environment for a sandbox: secrets,
// then (they win) env_token credentials, config-dir pointers and Git identity.
func (s *Service) sandboxEnv(ctx context.Context, owner *store.User, x *store.Sandbox) map[string]string {
	env, netHosts, _ := s.secretVars(ctx, owner.ID, x.EnvironmentID)
	var secrets []egress.Secret
	phKey, phErr := s.Secrets.Derive("placeholders")
	// Network secrets: the sandbox gets a stand-in, as for agent tokens.
	for name, hosts := range netHosts {
		if phErr != nil {
			delete(env, name) // no stand-in, so not the value either
			continue
		}
		ph := egress.Placeholder(phKey, x.ID+"/secret/"+name, env[name])
		secrets = append(secrets, egress.Secret{Placeholder: ph, Value: env[name], Hosts: hosts})
		env[name] = ph
	}
	for _, h := range s.Harnesses.List() {
		switch {
		case h.Strategy == harness.EnvToken && h.TokenEnv != "":
			tok, err := s.Runner.ReadVaultFile(ctx, owner.ID, h.ID, harness.TokenFile)
			if v := strings.TrimSpace(string(tok)); err == nil && v != "" {
				env[h.TokenEnv] = v
				// The sandbox gets a stand-in; the egress proxy sends the
				// token to the agent's hosts in its place.
				if h.Inject && phErr == nil && len(h.Egress) > 0 {
					ph := egress.Placeholder(phKey, x.ID+"/"+h.ID, v)
					env[h.TokenEnv] = ph
					secrets = append(secrets, egress.Secret{Placeholder: ph, Value: v, Hosts: h.Egress})
				}
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				s.Log.Warn("read vault token", "user", owner.ID, "harness", h.ID, "err", err)
			}
		case h.UsesDir() && h.ConfigDirEnv != "":
			env[h.ConfigDirEnv] = h.MountPath()
		}
	}
	if owner.GitName != "" {
		env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = owner.GitName, owner.GitName
	}
	if owner.GitEmail != "" {
		env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = owner.GitEmail, owner.GitEmail
	}
	gitEnv(env)
	for k, v := range policyOf(x).Env() {
		env[k] = v
	}
	// Without its secrets the proxy sends placeholders on: requests fail,
	// and no token leaks.
	if err := s.Runner.SetSecrets(ctx, x.DriverRef, secrets); err != nil {
		s.Log.Warn("give the egress proxy its secrets", "sandbox", x.ID, "err", err)
	}
	return env
}

// RestoreSecrets gives the egress proxies of running sandboxes their secrets
// again, which a runner keeps in memory only. runnerID limits it to one
// runner; empty is all.
func (s *Service) RestoreSecrets(ctx context.Context, runnerID string) {
	sbxs, err := s.Store.ListSandboxes(ctx, "")
	if err != nil {
		s.Log.Warn("restore secrets", "err", err)
		return
	}
	for _, x := range sbxs {
		if x.Status != store.SandboxRunning || (runnerID != "" && x.RunnerID != runnerID) {
			continue
		}
		owner, err := s.Store.GetUser(ctx, x.OwnerUserID)
		if err != nil {
			continue
		}
		s.sandboxEnv(ctx, owner, x)
	}
}

func (s *Service) runningSandbox(ctx context.Context, actor *store.User, name string) (*store.Sandbox, error) {
	x, err := s.ownSandbox(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if x.Status != store.SandboxRunning {
		return nil, invalid("sandbox %s is %s; start it first", name, x.Status)
	}
	return x, nil
}

// SandboxShell opens a terminal in one of the actor's sandboxes, with their
// credentials in the environment.
func (s *Service) SandboxShell(ctx context.Context, actor *store.User, name string, req ShellReq) (AttachFunc, error) {
	x, err := s.runningSandbox(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	ar := attachReq(req, s.sandboxEnv(ctx, actor, x))
	return func(ctx context.Context, stream io.ReadWriter) (int, error) {
		defer s.trackAttach(x.ID)()
		return s.Runner.Attach(ctx, x.DriverRef, ar, stream)
	}, nil
}

// ExecReq runs a non-interactive command in a sandbox.
type ExecReq struct {
	Command []string `json:"command"`
	Root    bool     `json:"root,omitempty"`
}

// SandboxExec runs a command in one of the actor's sandboxes.
func (s *Service) SandboxExec(ctx context.Context, actor *store.User, name string, req ExecReq) (runner.ExecResult, error) {
	x, err := s.runningSandbox(ctx, actor, name)
	if err != nil {
		return runner.ExecResult{}, err
	}
	if len(req.Command) == 0 {
		return runner.ExecResult{}, invalid("command is required")
	}
	ar := attachReq(ShellReq{Root: req.Root, Command: req.Command}, s.sandboxEnv(ctx, actor, x))
	return s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{Command: ar.Command, UID: ar.UID, Env: ar.Env, Cwd: ar.Cwd})
}

// ---------------------------------------------------------------------------
// Credentials

// AuthStatus is a harness with the actor's connection state.
type AuthStatus struct {
	harness.Harness
	Connection *store.AuthConnection `json:"connection,omitempty"`
	Checkable  bool                  `json:"checkable,omitempty"` // CheckAuth can ask the provider
	Quota      *store.AgentQuota     `json:"quota,omitempty"`     // the plan limits the agent last reported
}

// ListAuth lists harnesses and the actor's connections.
func (s *Service) ListAuth(ctx context.Context, actor *store.User) ([]AuthStatus, error) {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID}); err != nil {
		return nil, err
	}
	conns, err := s.Store.ListAuthConnections(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	byID := map[string]*store.AuthConnection{}
	for _, c := range conns {
		byID[c.HarnessID] = c
	}
	quotas, err := s.Store.ListAgentQuotas(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	var out []AuthStatus
	for _, h := range s.Harnesses.List() {
		if !h.Credentialed() {
			continue
		}
		c := byID[h.ID]
		// The agent's own login writes the file; nobody tells Cot.
		if h.UsesDir() && h.LoginFile != "" {
			if !s.Runner.HasVaultFile(ctx, actor.ID, h.ID, h.LoginFile) {
				c = nil
			} else if c == nil {
				c = &store.AuthConnection{UserID: actor.ID, HarnessID: h.ID, Strategy: string(h.Strategy), Status: "unverified"}
			}
		}
		st := AuthStatus{Harness: h, Connection: c, Checkable: h.ID == "gh" || keycheck.Checks(h.ID)}
		if c != nil {
			st.Quota = quotas[h.ID]
		}
		out = append(out, st)
	}
	return out, nil
}

// SetToken stores an env_token credential in the actor's vault. The token is
// never logged or audited.
func (s *Service) SetToken(ctx context.Context, actor *store.User, harnessID, token, label string) (*store.AuthConnection, error) {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID}); err != nil {
		return nil, err
	}
	h, err := s.Harnesses.Get(harnessID)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if h.Strategy != harness.EnvToken {
		return nil, invalid("%s uses %s credentials: %s", h.ID, h.Strategy, h.LoginHint)
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\n\r\x00") || len(token) > 8192 {
		return nil, invalid("token must be a single non-empty line")
	}
	if !strings.HasPrefix(token, h.TokenPrefix) {
		return nil, invalid("this is not a %s token (it should start with %s): %s", h.DisplayName, h.TokenPrefix, h.LoginHint)
	}
	status, verified, account, err := s.checkToken(ctx, h, token)
	if err != nil {
		return nil, err
	}
	if label == "" {
		label = account
	}
	if err := s.Runner.WriteVaultFile(ctx, actor.ID, h.ID, harness.TokenFile, []byte(token+"\n")); err != nil {
		return nil, err
	}
	c := &store.AuthConnection{UserID: actor.ID, HarnessID: h.ID, Strategy: string(h.Strategy), Status: status, LastVerifiedAt: verified, AccountLabel: label}
	if err := s.Store.UpsertAuthConnection(ctx, c); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "auth.connect", "auth_connection", actor.ID+"/"+h.ID, map[string]any{"strategy": h.Strategy, "label": label})
	s.reloadAgents(ctx, actor, h.ID)
	return c, nil
}

// checkToken asks the provider about a token, where that costs nothing. A
// provider that cannot be reached leaves it unverified; one that rejects it
// is an error that says how to fix it.
func (s *Service) checkToken(ctx context.Context, h harness.Harness, token string) (status, verified, account string, err error) {
	ok := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	switch {
	case h.ID == "gh":
		g, err := s.GitHub.User(ctx, token)
		var ge *github.Error
		switch {
		case err == nil:
			return "ok", ok(), g.Login, nil
		case errors.As(err, &ge) && ge.Status == http.StatusUnauthorized:
			return "", "", "", invalid("GitHub rejected this token. Check that you copied all of it and that it has not expired")
		}
	case keycheck.Checks(h.ID):
		switch s.Keys.Check(ctx, h.ID, token) {
		case keycheck.Accepted:
			return "ok", ok(), "", nil
		case keycheck.Rejected:
			return "", "", "", invalid("%s was rejected. Check that you copied all of it and that the key is still active", h.DisplayName)
		}
	}
	return "unverified", "", "", nil
}

// CheckAuth asks the provider again about the actor's saved token.
func (s *Service) CheckAuth(ctx context.Context, actor *store.User, harnessID string) (*store.AuthConnection, error) {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID}); err != nil {
		return nil, err
	}
	h, err := s.Harnesses.Get(harnessID)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if h.Strategy != harness.EnvToken || !(h.ID == "gh" || keycheck.Checks(h.ID)) {
		return nil, invalid("Cot cannot check %s itself; it is checked when the agent next uses it", h.DisplayName)
	}
	raw, err := s.Runner.ReadVaultFile(ctx, actor.ID, h.ID, harness.TokenFile)
	if err != nil {
		return nil, invalid("%s is not connected", h.DisplayName)
	}
	status, _, _, err := s.checkToken(ctx, h, strings.TrimSpace(string(raw)))
	switch {
	case err != nil:
		status = "error"
	case status == "unverified":
		return nil, invalid("%s could not be reached. Try again in a minute", h.DisplayName)
	}
	if err := s.Store.SetAuthStatus(ctx, actor.ID, h.ID, status); err != nil {
		return nil, err
	}
	conns, err := s.Store.ListAuthConnections(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range conns {
		if c.HarnessID == h.ID {
			return c, nil
		}
	}
	return nil, invalid("%s is not connected", h.DisplayName)
}

// authFailure matches what agents say when their credentials do not work.
var authFailure = regexp.MustCompile(`(?i)authenticat|unauthorized|invalid api key|api key not valid|oauth token|/login`)

// credentialUsed records what a finished turn says about the credential of
// its agent.
func (s *Service) credentialUsed(ctx context.Context, sessionID string, failed bool, msg string) {
	if failed && !authFailure.MatchString(msg) {
		return
	}
	e, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	h, err := s.Harnesses.Get(e.HarnessID)
	if err != nil || !h.Credentialed() {
		return
	}
	status := "ok"
	if failed {
		status = "error"
	}
	if h.UsesDir() {
		if !s.Runner.HasVaultFile(ctx, e.OwnerUserID, h.ID, h.LoginFile) {
			return
		}
		conns, err := s.Store.ListAuthConnections(ctx, e.OwnerUserID)
		if err != nil {
			return
		}
		if !slices.ContainsFunc(conns, func(c *store.AuthConnection) bool { return c.HarnessID == h.ID }) {
			_ = s.Store.UpsertAuthConnection(ctx, &store.AuthConnection{UserID: e.OwnerUserID, HarnessID: h.ID, Strategy: string(h.Strategy), Status: status})
		}
	}
	_ = s.Store.SetAuthStatus(ctx, e.OwnerUserID, h.ID, status)
}

// RemoveAuth deletes the actor's credentials for a harness.
func (s *Service) RemoveAuth(ctx context.Context, actor *store.User, harnessID string) error {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID}); err != nil {
		return err
	}
	h, err := s.Harnesses.Get(harnessID)
	if err != nil {
		return invalid("%v", err)
	}
	if err := s.Runner.RemoveVaultHarness(ctx, actor.ID, h.ID); err != nil {
		return err
	}
	if err := s.Store.DeleteAuthConnection(ctx, actor.ID, h.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "auth.disconnect", "auth_connection", actor.ID+"/"+h.ID, nil)
	s.reloadAgents(ctx, actor, h.ID)
	return nil
}

// ---------------------------------------------------------------------------
// Audit

// ListAudit returns recent audit events (admin only).
func (s *Service) ListAudit(ctx context.Context, actor *store.User, limit int) ([]*store.AuditEvent, error) {
	if err := authz.Can(actor, authz.AuditRead, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListAudit(ctx, limit)
}
