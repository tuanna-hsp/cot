package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Environments are recipes: a setup script that runners build and cache, a
// startup script that runs in each session, and an allowlist.

// DefaultEnvironment always exists, so that a session can start before anyone
// has set one up. Only admins change it, as it has no maintainers.
const DefaultEnvironment = "default"

const (
	maxScript      = 64 << 10
	maxScriptLimit = 2 * time.Hour
)

// EnsureDefaultEnvironment creates the default environment if it is missing.
func (s *Service) EnsureDefaultEnvironment(ctx context.Context) error {
	if _, err := s.Store.GetEnvironmentByName(ctx, DefaultEnvironment); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	err := s.Store.CreateEnvironment(ctx, &store.Environment{ID: ident.Random(8), Name: DefaultEnvironment})
	if errors.Is(err, store.ErrConflict) {
		return nil
	}
	return err
}

// CreateEnvironmentReq creates an environment.
type CreateEnvironmentReq struct {
	Name string `json:"name"`
	EnvironmentReq
}

// EnvironmentReq changes the fields of an environment that are set.
type EnvironmentReq struct {
	SetupScript    *string `json:"setup_script,omitempty"`
	SetupTimeout   *int    `json:"setup_timeout,omitempty"` // seconds
	StartupScript  *string `json:"startup_script,omitempty"`
	StartupTimeout *int    `json:"startup_timeout,omitempty"` // seconds
}

func checkScript(what string, script *string, limit *int, max time.Duration) error {
	if script != nil {
		v := strings.TrimSpace(strings.ReplaceAll(*script, "\r\n", "\n"))
		if len(v) > maxScript || strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return invalid("the %s must be text of at most %d KB", what, maxScript>>10)
		}
		*script = v
	}
	if limit != nil && (*limit < 1 || *limit > int(max.Seconds())) {
		return invalid("the time limit of the %s must be between 1 second and %d minutes", what, int(max.Minutes()))
	}
	return nil
}

func (r *EnvironmentReq) check() error {
	if err := checkScript("setup script", r.SetupScript, r.SetupTimeout, maxScriptLimit); err != nil {
		return err
	}
	return checkScript("startup script", r.StartupScript, r.StartupTimeout, maxStartupTimeout)
}

// CreateEnvironment creates an environment; the creator becomes its
// maintainer. Runners build it when a session first needs it.
func (s *Service) CreateEnvironment(ctx context.Context, actor *store.User, req CreateEnvironmentReq) (*store.Environment, error) {
	if err := authz.Can(actor, authz.EnvironmentCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := ident.Check("environment name", req.Name); err != nil {
		return nil, invalid("%v", err)
	}
	if err := req.check(); err != nil {
		return nil, err
	}
	t := &store.Environment{ID: ident.Random(8), Name: req.Name, CreatedBy: actor.ID, Maintainers: []string{actor.ID}}
	if req.SetupScript != nil {
		t.SetupScript = *req.SetupScript
	}
	if req.SetupTimeout != nil {
		t.SetupTimeout = *req.SetupTimeout
	}
	if req.StartupScript != nil {
		t.StartupScript = *req.StartupScript
	}
	if req.StartupTimeout != nil {
		t.StartupTimeout = *req.StartupTimeout
	}
	if err := s.Store.CreateEnvironment(ctx, t); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "environment.create", "environment", t.Name, map[string]any{"setup_script": t.SetupScript != "", "startup_script": t.StartupScript != ""})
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

// UpdateEnvironment changes an environment's scripts. A new setup script is
// built by the next session on each runner; a new startup script runs from
// each session's next start.
func (s *Service) UpdateEnvironment(ctx context.Context, actor *store.User, name string, req EnvironmentReq) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if err := req.check(); err != nil {
		return nil, err
	}
	err = s.Store.UpdateEnvironment(ctx, t.ID, actor.ID, store.EnvironmentUpdate{SetupScript: req.SetupScript, SetupTimeout: req.SetupTimeout,
		StartupScript: req.StartupScript, StartupTimeout: req.StartupTimeout})
	if err != nil {
		return nil, err
	}
	changed := map[string]any{}
	if req.SetupScript != nil && *req.SetupScript != t.SetupScript {
		changed["setup_script"] = true
	}
	if req.StartupScript != nil && *req.StartupScript != t.StartupScript {
		changed["startup_script"] = true
	}
	if req.SetupTimeout != nil {
		changed["setup_timeout"] = *req.SetupTimeout
	}
	if req.StartupTimeout != nil {
		changed["startup_timeout"] = *req.StartupTimeout
	}
	s.Audit.Record(ctx, actor.ID, "environment.update", "environment", name, changed)
	return s.Store.GetEnvironment(ctx, t.ID)
}

// DeleteEnvironment deletes an environment and its builds. Sessions made from
// it keep running.
func (s *Service) DeleteEnvironment(ctx context.Context, actor *store.User, name string) error {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return err
	}
	if t.Name == DefaultEnvironment {
		return invalid("the default environment cannot be deleted; change it instead")
	}
	builds, err := s.Store.ListBuilds(ctx, t.ID, "")
	if err != nil {
		return err
	}
	for _, b := range builds {
		func() {
			defer s.lockWorkspace("build/" + b.RunnerID + "/" + t.ID)()
			s.deleteBuild(ctx, b)
		}()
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
		if err := s.Store.AddMaintainer(ctx, t.ID, userID); err != nil {
			return nil, err
		}
	} else {
		if len(t.Maintainers) == 1 && t.Maintainers[0] == userID && t.Name != DefaultEnvironment {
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
