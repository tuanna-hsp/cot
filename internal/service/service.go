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
	// NoSandboxes is set when the embedded runner runs no sandboxes (package
	// hub): every environment is on a remote runner.
	NoSandboxes bool
	// SlackAPI replaces https://slack.com/api in tests.
	SlackAPI string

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
	envs, err := s.Store.ListEnvironments(ctx)
	if err != nil {
		return err
	}
	for _, t := range envs {
		if away[t.OriginRunnerID] {
			continue
		}
		st, ok := seen[t.DriverRef]
		switch {
		case !ok:
			_ = s.Store.SetEnvironmentStatus(ctx, t.ID, store.EnvironmentError)
		case t.Status == store.EnvironmentCreating:
			_ = s.Store.SetEnvironmentStatus(ctx, t.ID, store.EnvironmentError)
		case st == "running" || st == "frozen":
			_ = s.Store.SetEnvironmentStatus(ctx, t.ID, store.EnvironmentRunning)
		case st == "stopped":
			_ = s.Store.SetEnvironmentStatus(ctx, t.ID, store.EnvironmentStopped)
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
	_ = s.Store.ReleaseLocksHeldBy(ctx, id)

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
// Environments

// CreateEnvironmentReq creates an environment.
type CreateEnvironmentReq struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	VM    bool   `json:"vm,omitempty"`
	// Agents are the agent CLIs to install: nil means all, an empty list none.
	Agents []string `json:"agents"`
	// Runner is the name of the runner to make it on; empty is this machine.
	Runner string `json:"runner,omitempty"`
}

// CreateEnvironment creates an environment and its first snapshot; the creator
// becomes its maintainer.
func (s *Service) CreateEnvironment(ctx context.Context, actor *store.User, req CreateEnvironmentReq) (*store.Environment, error) {
	if err := authz.Can(actor, authz.EnvironmentCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := ident.Check("environment name", req.Name); err != nil {
		return nil, invalid("%v", err)
	}
	if req.Image == "" {
		req.Image = "debian/12"
	}
	if strings.ContainsAny(req.Image, " :") {
		return nil, invalid("image must be an alias on the image server, e.g. debian/12 or ubuntu/24.04")
	}
	agents, err := s.checkAgents(req.Agents)
	if err != nil {
		return nil, err
	}
	typ := "container"
	if req.VM {
		typ = "vm"
	}
	if req.Runner == "" {
		if req.Runner, err = s.defaultRunner(ctx, actor); err != nil {
			return nil, err
		}
	}
	rn, err := s.usableRunner(ctx, actor, req.Runner)
	if err != nil {
		return nil, err
	}
	t := &store.Environment{
		ID: ident.Random(8), Name: req.Name, OriginRunnerID: rn.ID, InstanceType: typ, Image: req.Image,
		Status: store.EnvironmentCreating, DriverRef: "env-" + req.Name, CreatedByUserID: actor.ID, Maintainers: []string{actor.ID},
	}
	if err := s.Store.CreateEnvironment(ctx, t); err != nil {
		return nil, err
	}
	// It takes a while: go on if the user leaves the page.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Minute)
	defer cancel()
	s.Audit.Record(ctx, actor.ID, "environment.create", "environment", t.Name, map[string]any{"image": req.Image, "type": typ, "agents": agents})
	err = s.Runner.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Runner: rn.ID, Ref: t.DriverRef, Image: req.Image, VM: req.VM})
	if err == nil {
		if err = s.installAgents(ctx, t, agents); err != nil {
			err = fmt.Errorf("%w\nTry again, or leave that agent out", err)
		}
	}
	if err != nil {
		_ = s.Runner.Delete(context.WithoutCancel(ctx), t.DriverRef)
		_ = s.Store.DeleteEnvironment(context.WithoutCancel(ctx), t.ID)
		return nil, fmt.Errorf("create environment: %w", err)
	}
	s.touchEnvironment(t.ID)
	_ = s.Store.SetEnvironmentStatus(ctx, t.ID, store.EnvironmentRunning)
	// Sessions need a snapshot, so that they can start right away.
	if _, err := s.CreateSnapshot(ctx, actor, CreateSnapshotReq{Environment: t.Name, Notes: "as created"}); err != nil {
		return nil, fmt.Errorf("%s was created, but its first snapshot failed. Take one yourself before you start a session: %w", t.Name, err)
	}
	return s.Store.GetEnvironment(ctx, t.ID)
}

// ListEnvironments lists environments.
func (s *Service) ListEnvironments(ctx context.Context, actor *store.User) ([]*store.Environment, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListEnvironments(ctx)
}

// GetEnvironment loads an environment.
func (s *Service) GetEnvironment(ctx context.Context, actor *store.User, name string) (*store.Environment, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.GetEnvironmentByName(ctx, name)
}

func (s *Service) editableEnvironment(ctx context.Context, actor *store.User, name string) (*store.Environment, error) {
	t, err := s.Store.GetEnvironmentByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := authz.Can(actor, authz.EnvironmentEdit, s.environmentRes(t)); err != nil {
		return nil, err
	}
	return t, nil
}

// requireLock acquires the edit lock for actor if free. It fails if another
// user holds it.
func (s *Service) requireLock(ctx context.Context, actor *store.User, t *store.Environment) (acquired bool, err error) {
	if t.LockHolder == actor.ID {
		return false, nil
	}
	if err := s.Store.AcquireLock(ctx, t.ID, actor.ID); err != nil {
		return false, err
	}
	s.Audit.Record(ctx, actor.ID, "environment.lock", "environment", t.Name, map[string]any{"implicit": true})
	return true, nil
}

// LockEnvironment takes the edit lock.
func (s *Service) LockEnvironment(ctx context.Context, actor *store.User, name string) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if err := s.Store.AcquireLock(ctx, t.ID, actor.ID); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "environment.lock", "environment", name, nil)
	return s.Store.GetEnvironment(ctx, t.ID)
}

// UnlockEnvironment releases the edit lock. Releasing someone else's lock needs
// force and admin rights.
func (s *Service) UnlockEnvironment(ctx context.Context, actor *store.User, name string, force bool) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if t.LockHolder == "" {
		return t, nil
	}
	if t.LockHolder != actor.ID {
		if !force {
			return nil, fmt.Errorf("%w (%s); an admin can break it with --force", store.ErrLocked, t.LockHolder)
		}
		if err := authz.Can(actor, authz.EnvironmentBreak, authz.Resource{}); err != nil {
			return nil, err
		}
		s.Audit.Record(ctx, actor.ID, "environment.break_lock", "environment", name, map[string]any{"holder": t.LockHolder})
	} else {
		s.Audit.Record(ctx, actor.ID, "environment.unlock", "environment", name, nil)
	}
	if err := s.Store.ReleaseLock(ctx, t.ID); err != nil {
		return nil, err
	}
	return s.Store.GetEnvironment(ctx, t.ID)
}

// DeleteEnvironment deletes an environment and all its snapshots. Existing sandboxes
// are independent copies and keep running.
func (s *Service) DeleteEnvironment(ctx context.Context, actor *store.User, name string) error {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return err
	}
	if t.LockHolder != "" && t.LockHolder != actor.ID {
		return fmt.Errorf("%w (%s)", store.ErrLocked, t.LockHolder)
	}
	if err := s.Runner.Delete(ctx, t.DriverRef); err != nil {
		return err
	}
	if err := s.Store.DeleteEnvironment(ctx, t.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "environment.delete", "environment", name, nil)
	return nil
}

// SetMaintainer adds or removes a maintainer.
func (s *Service) SetMaintainer(ctx context.Context, actor *store.User, name, userID string, add bool) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if add {
		u, err := s.Store.GetUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		if u.Status != store.UserActive {
			return nil, invalid("user %s is not active", userID)
		}
		err = s.Store.AddMaintainer(ctx, t.ID, userID)
		if err != nil {
			return nil, err
		}
	} else {
		if len(t.Maintainers) == 1 && t.Maintainers[0] == userID {
			return nil, invalid("cannot remove the last maintainer")
		}
		if err := s.Store.RemoveMaintainer(ctx, t.ID, userID); err != nil {
			return nil, err
		}
	}
	act := "environment.maintainer.remove"
	if add {
		act = "environment.maintainer.add"
	}
	s.Audit.Record(ctx, actor.ID, act, "environment", name, map[string]any{"user": userID})
	return s.Store.GetEnvironment(ctx, t.ID)
}

// AttachFunc runs a prepared interactive session on stream and returns the
// exit code. Preparing first lets the API report authorization errors as
// normal HTTP responses before it takes over the connection.
type AttachFunc func(ctx context.Context, stream io.ReadWriter) (int, error)

// EnvironmentShell prepares a terminal in an environment. It takes the edit lock.
func (s *Service) EnvironmentShell(ctx context.Context, actor *store.User, name string, req ShellReq) (AttachFunc, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireLock(ctx, actor, t); err != nil {
		return nil, err
	}
	release, err := s.useEnvironment(ctx, t)
	if err != nil {
		return nil, err
	}
	release() // for now: the connection may never come
	s.Audit.Record(ctx, actor.ID, "environment.shell", "environment", name, map[string]any{"root": req.Root})
	// An empty HISTFILE keeps no shell history: it would end up in every session
	// and make the credential scan refuse the next snapshot.
	ar := attachReq(req, map[string]string{"HISTFILE": ""})
	return func(ctx context.Context, stream io.ReadWriter) (int, error) {
		release, err := s.useEnvironment(ctx, t)
		if err != nil {
			return -1, err
		}
		defer release()
		return s.Runner.Attach(ctx, t.DriverRef, ar, stream)
	}, nil
}

// ---------------------------------------------------------------------------
// Snapshots

// CreateSnapshotReq snapshots an environment.
type CreateSnapshotReq struct {
	Environment string `json:"environment"`
	Label       string `json:"label,omitempty"`
	Notes       string `json:"notes,omitempty"`
	// AllowPaths overrides credential-scan findings (admin only, audited).
	AllowPaths []string `json:"allow_paths,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// ScanFailed is returned when the credential scan blocks a snapshot.
type ScanFailed struct{ *runner.ScanError }

func (e ScanFailed) Unwrap() error { return e.ScanError }

// CreateSnapshot takes a credential-scanned snapshot and releases the edit lock.
func (s *Service) CreateSnapshot(ctx context.Context, actor *store.User, req CreateSnapshotReq) (*store.Snapshot, error) {
	t, err := s.editableEnvironment(ctx, actor, req.Environment)
	if err != nil {
		return nil, err
	}
	if len(req.AllowPaths) > 0 {
		if err := authz.Can(actor, authz.ScanOverride, authz.Resource{}); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Reason) == "" {
			return nil, invalid("a reason is required to override credential-scan findings")
		}
	}
	if req.Label == "" {
		snaps, err := s.Store.ListSnapshots(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		req.Label = fmt.Sprintf("v%d", len(snaps)+1)
		for i := len(snaps) + 2; s.snapshotExists(snaps, req.Label); i++ {
			req.Label = fmt.Sprintf("v%d", i)
		}
	}
	if err := ident.Check("snapshot label", req.Label); err != nil {
		return nil, invalid("%v", err)
	}
	if _, err := s.Store.GetSnapshot(ctx, t.ID, req.Label); err == nil {
		return nil, fmt.Errorf("%w: snapshot %s@%s", store.ErrConflict, t.Name, req.Label)
	}
	if _, err := s.requireLock(ctx, actor, t); err != nil {
		return nil, err
	}
	// Only a running environment can say what is in it.
	release, err := s.useEnvironment(ctx, t)
	if err != nil {
		return nil, err
	}
	defer release()
	repos, agents := s.environmentRepos(ctx, t), s.snapshotAgents(ctx, t)
	res, err := s.Runner.Snapshot(ctx, runner.SnapshotReq{EnvironmentRef: t.DriverRef, Label: req.Label, AllowPaths: req.AllowPaths})
	if err != nil {
		var se *runner.ScanError
		if errors.As(err, &se) {
			s.Audit.Record(ctx, actor.ID, "snapshot.scan_blocked", "environment", t.Name, map[string]any{"label": req.Label, "findings": se.Findings})
			return nil, ScanFailed{se}
		}
		return nil, err
	}
	scan, _ := json.Marshal(map[string]any{"ok": true, "overridden": res.Overridden, "scan_ms": res.ScanMS})
	sn := &store.Snapshot{ID: ident.Random(8), EnvironmentID: t.ID, OriginRunnerID: t.OriginRunnerID, Label: req.Label,
		DriverSnapshotRef: res.Ref, ScanResultJSON: string(scan), Notes: req.Notes, Repos: repos, Agents: agents, CreatedByUserID: actor.ID}
	if err := s.Store.CreateSnapshot(ctx, sn); err != nil {
		_ = s.Runner.DeleteSnapshot(context.WithoutCancel(ctx), t.DriverRef, req.Label)
		return nil, err
	}
	details := map[string]any{"label": req.Label}
	if len(res.Overridden) > 0 {
		details["overridden"] = res.Overridden
		details["reason"] = req.Reason
	}
	s.Audit.Record(ctx, actor.ID, "snapshot.create", "environment", t.Name, details)
	if err := s.Store.ReleaseLock(ctx, t.ID); err == nil {
		s.Audit.Record(ctx, actor.ID, "environment.unlock", "environment", t.Name, map[string]any{"after_snapshot": req.Label})
	}
	sn.EnvironmentName = t.Name
	return sn, nil
}

func (s *Service) snapshotExists(snaps []*store.Snapshot, label string) bool {
	for _, x := range snaps {
		if x.Label == label {
			return true
		}
	}
	return false
}

// ListSnapshots lists snapshots, optionally of one environment.
func (s *Service) ListSnapshots(ctx context.Context, actor *store.User, environment string) ([]*store.Snapshot, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	id := ""
	if environment != "" {
		t, err := s.Store.GetEnvironmentByName(ctx, environment)
		if err != nil {
			return nil, err
		}
		id = t.ID
	}
	return s.Store.ListSnapshots(ctx, id)
}

// DeleteSnapshot deletes a snapshot. Sandboxes cloned from it are unaffected.
func (s *Service) DeleteSnapshot(ctx context.Context, actor *store.User, environment, label string) error {
	t, err := s.editableEnvironment(ctx, actor, environment)
	if err != nil {
		return err
	}
	sn, err := s.Store.GetSnapshot(ctx, t.ID, label)
	if err != nil || label == "" {
		return store.ErrNotFound
	}
	if err := s.Runner.DeleteSnapshot(ctx, t.DriverRef, sn.Label); err != nil {
		return err
	}
	if err := s.Store.DeleteSnapshot(ctx, sn.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "snapshot.delete", "environment", t.Name, map[string]any{"label": label})
	return nil
}

// ---------------------------------------------------------------------------
// Sandboxes

// CloneReq clones a sandbox from a snapshot.
type CloneReq struct {
	Name        string        `json:"name,omitempty"`
	Environment string        `json:"environment"`
	Label       string        `json:"label,omitempty"` // default: latest
	Limits      runner.Limits `json:"limits,omitempty"`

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

// CreateSandbox clones a snapshot into a new sandbox owned by actor.
func (s *Service) CreateSandbox(ctx context.Context, actor *store.User, req CloneReq) (*store.Sandbox, error) {
	if err := authz.Can(actor, authz.SnapshotClone, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	t, err := s.Store.GetEnvironmentByName(ctx, req.Environment)
	if err != nil {
		return nil, fmt.Errorf("environment %q: %w", req.Environment, err)
	}
	sn, err := s.Store.GetSnapshot(ctx, t.ID, req.Label)
	if err != nil {
		return nil, fmt.Errorf("snapshot of %s: %w (take one with `cot snapshot create %s`)", t.Name, err, t.Name)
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
	if _, err := s.usableRunner(ctx, actor, t.OriginRunnerID); err != nil {
		return nil, err
	}
	x := &store.Sandbox{ID: ident.Random(8), EnvironmentID: t.ID, SnapshotID: sn.ID, RunnerID: t.OriginRunnerID, OwnerUserID: actor.ID, Name: req.Name,
		DriverRef: "sbx-" + ident.Random(6), Status: store.SandboxProvisioning, LimitsJSON: string(limJSON), Managed: req.managed}
	if err := s.Store.CreateSandbox(ctx, x, actor.MaxRunningSandboxes); err != nil {
		return nil, err
	}
	token := randomToken()
	if err := s.Store.SetSandboxAgentToken(ctx, x.ID, token); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "sandbox.create", "sandbox", actor.ID+"/"+x.Name, map[string]any{"snapshot": t.Name + "@" + sn.Label, "ref": x.DriverRef})
	pol := s.egressOf(t)
	_, err = s.Runner.Clone(ctx, runner.CloneReq{Ref: x.DriverRef, SnapshotRef: sn.DriverSnapshotRef, Owner: actor.ID, Creds: s.dirHarnesses(), Limits: lim, Egress: pol, AgentToken: token})
	if err != nil {
		_ = s.Store.SetSandboxStatus(context.WithoutCancel(ctx), x.ID, store.SandboxError, err.Error())
		return nil, fmt.Errorf("clone: %w", err)
	}
	if err := s.recordEgress(ctx, x, pol); err != nil {
		return nil, err
	}
	_ = s.Store.SetSandboxStatus(ctx, x.ID, store.SandboxRunning, "")
	return s.Store.GetSandbox(ctx, actor.ID, x.Name)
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
