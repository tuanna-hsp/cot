package service

import (
	"context"
	"errors"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestUsageAndQuota(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.echoHarness(t)
	e.environment(t, e.alice, "myapp")
	t.Cleanup(e.svc.Shutdown)
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)

	u, err := e.svc.GetSessionUsage(ctx, e.alice, s.ID)
	if err != nil || !u.Running || u.Memory == 0 || u.CPUAllocated == 0 {
		t.Fatalf("usage of a running session: %+v %v", u, err)
	}
	if _, err := e.svc.GetSessionUsage(ctx, e.bob, s.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob read alice's usage: %v", err)
	}
	if q, err := e.svc.GetQuota(ctx, e.alice); err != nil || q.Running != 1 || q.MaxRunning != 2 {
		t.Fatalf("quota: %+v %v", q, err)
	}

	if _, err := e.svc.SetMaxRunning(ctx, e.bob, "alice", 9); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("a member changed a cap: %v", err)
	}
	if _, err := e.svc.SetMaxRunning(ctx, e.admin, "alice", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cap of 0: %v", err)
	}
	if u, err := e.svc.SetMaxRunning(ctx, e.admin, "alice", 5); err != nil || u.MaxRunningSandboxes != 5 {
		t.Fatalf("set cap: %+v %v", u, err)
	}
	alice, _ := e.svc.Store.GetUser(ctx, "alice")
	if q, _ := e.svc.GetQuota(ctx, alice); q.MaxRunning != 5 {
		t.Fatalf("quota after the change: %+v", q)
	}
}
