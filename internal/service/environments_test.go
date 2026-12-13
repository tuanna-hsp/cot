package service

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestEnvironmentsRunOnlyWhenUsed(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	expect := func(want, when string) {
		t.Helper()
		env, err := e.svc.Store.GetEnvironmentByName(ctx, "myapp")
		if err != nil {
			t.Fatal(err)
		}
		if got := e.fr.Instances[env.DriverRef].Status; env.Status != want || got != want {
			t.Fatalf("%s: %s in the store, %s in the runner, want %s", when, env.Status, got, want)
		}
	}
	e.svc.Defaults.IdleTimeout = time.Hour
	e.svc.PauseIdle(ctx)
	expect("running", "before the timeout")
	e.svc.Defaults.IdleTimeout = time.Nanosecond
	e.svc.PauseIdle(ctx)
	expect("stopped", "after the timeout")

	// An open shell starts it and keeps it running.
	run, err := e.svc.EnvironmentShell(ctx, e.alice, "myapp", ShellReq{Root: true})
	if err != nil {
		t.Fatal(err)
	}
	expect("running", "shell requested")
	e.svc.PauseIdle(ctx)
	expect("stopped", "a shell that never connected")
	e.fr.AttachHook = func(context.Context, runner.AttachReq, io.ReadWriter) (int, error) {
		e.svc.PauseIdle(ctx)
		expect("running", "in the shell")
		return 0, nil
	}
	if _, err := run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e.svc.PauseIdle(ctx)
	expect("stopped", "after the shell")

	// So does a snapshot.
	if _, err := e.svc.CreateSnapshot(ctx, e.alice, CreateSnapshotReq{Environment: "myapp"}); err != nil {
		t.Fatal(err)
	}
	expect("running", "after a snapshot")

	// cotd does not know how long it has been running before its own start.
	e.svc.live.envUsed = map[string]time.Time{}
	e.svc.PauseIdle(ctx)
	expect("running", "after a restart")
	e.svc.PauseIdle(ctx)
	expect("stopped", "idle after a restart")

	env, _ := e.svc.Store.GetEnvironmentByName(ctx, "myapp")
	_ = e.svc.Store.SetEnvironmentStatus(ctx, env.ID, store.EnvironmentCreating)
	if _, err := e.svc.EnvironmentShell(ctx, e.alice, "myapp", ShellReq{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("shell during creation: %v", err)
	}
}
