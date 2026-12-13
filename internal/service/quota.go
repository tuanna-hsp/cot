package service

import (
	"context"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Quota is how many of the actor's sessions run, out of how many may.
type Quota struct {
	Running    int `json:"running"`
	MaxRunning int `json:"max_running"` // 0: no limit
}

// GetQuota reports the actor's running sessions and their cap.
func (s *Service) GetQuota(ctx context.Context, actor *store.User) (*Quota, error) {
	if err := authz.Can(actor, authz.SandboxControl, authz.Resource{Owner: actor.ID}); err != nil {
		return nil, err
	}
	n, err := s.Store.CountRunning(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	return &Quota{Running: n, MaxRunning: actor.MaxRunningSandboxes}, nil
}

// SetMaxRunning changes how many sessions a user may run at once (admin
// only). A lower cap pauses nothing now; it applies when the next one starts.
func (s *Service) SetMaxRunning(ctx context.Context, actor *store.User, id string, n int) (*store.User, error) {
	if err := authz.Can(actor, authz.UserManage, authz.Resource{}); err != nil {
		return nil, err
	}
	if n < 1 || n > 64 {
		return nil, invalid("the number of running sessions must be between 1 and 64")
	}
	u, err := s.Store.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Status != store.UserActive {
		return nil, invalid("user %s is not active", id)
	}
	old := u.MaxRunningSandboxes
	u.MaxRunningSandboxes = n
	if err := s.Store.UpdateUser(ctx, u); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "user.set_max_running", "user", id, map[string]any{"from": old, "to": n})
	return u, nil
}
