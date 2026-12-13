package service

import (
	"context"
	"fmt"
	"time"

	"github.com/tuanna-hsp/cot/internal/store"
)

// Users never start or stop an environment: whatever needs a running one calls
// useEnvironment, and stopIdleEnvironments stops it later.

// useEnvironment starts an environment and keeps it running until the result is
// called.
func (s *Service) useEnvironment(ctx context.Context, t *store.Environment) (func(), error) {
	switch t.Status {
	case store.EnvironmentCreating:
		return nil, invalid("%s is still being created; try again in a minute", t.Name)
	case store.EnvironmentError:
		return nil, invalid("%s does not work: its creation was interrupted or its files are missing. Delete it with `cot environment rm %s` and create it again", t.Name, t.Name)
	}
	defer s.lockWorkspace(t.ID)()
	if err := s.Runner.Start(ctx, t.DriverRef); err != nil {
		return nil, fmt.Errorf("start the environment: %w", err)
	}
	t.Status = store.EnvironmentRunning
	_ = s.Store.SetEnvironmentStatus(ctx, t.ID, t.Status)
	release := s.trackAttach(t.ID)
	return func() {
		s.touchEnvironment(t.ID)
		release()
	}, nil
}

func (s *Service) touchEnvironment(id string) {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.envUsed[id] = time.Now()
}

// stopIdleEnvironments stops environments that nobody has used since then.
func (s *Service) stopIdleEnvironments(ctx context.Context, since time.Time) {
	ts, err := s.Store.ListEnvironments(ctx)
	if err != nil {
		s.Log.Warn("idle check", "err", err)
		return
	}
	for _, t := range ts {
		if stopped, err := s.stopIdleEnvironment(ctx, t.ID, since); err != nil {
			s.Log.Warn("stop idle environment", "environment", t.Name, "err", err)
		} else if stopped {
			s.Log.Info("stopped idle environment", "environment", t.Name)
		}
	}
}

func (s *Service) stopIdleEnvironment(ctx context.Context, id string, since time.Time) (bool, error) {
	m := s.workspaceMutex(id)
	if !m.TryLock() {
		return false, nil
	}
	defer m.Unlock()
	t, err := s.Store.GetEnvironment(ctx, id)
	if err != nil {
		return false, err
	}
	if t.Status != store.EnvironmentRunning || s.hasTerminal(id) {
		return false, nil
	}
	l := s.state()
	l.mu.Lock()
	used, known := l.envUsed[id]
	if !known { // running since before cotd started: the time counts from now
		l.envUsed[id] = time.Now()
	}
	l.mu.Unlock()
	if !known || used.After(since) {
		return false, nil
	}
	if err := s.Runner.Stop(ctx, t.DriverRef); err != nil {
		return false, err
	}
	return true, s.Store.SetEnvironmentStatus(ctx, id, store.EnvironmentStopped)
}
