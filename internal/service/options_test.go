package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/store"
)

// An agent's options are known before the user's first session with it, and
// the sandbox used to learn them is gone afterwards.
func TestLearnHarnessOptions(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.echoHarness(t)
	e.environment(t, e.alice, "myapp")
	t.Cleanup(e.svc.Shutdown)

	for range 3 { // repeated page loads learn once
		if err := e.svc.LearnHarnessOptions(ctx, e.alice, "echo", "myapp"); err != nil {
			t.Fatal(err)
		}
	}
	if xs, _ := e.svc.Store.ListSandboxes(ctx, "alice"); len(xs) > 1 {
		t.Fatalf("learning started %d sandboxes", len(xs))
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		o, _ := e.svc.HarnessOptions(ctx, e.alice)
		xs, _ := e.svc.Store.ListSandboxes(ctx, "alice")
		if len(o["echo"].Config) > 0 && len(o["echo"].Modes) > 0 && len(xs) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("options %v, sandboxes left %d", o, len(xs))
		}
	}
	if ss, _ := e.svc.ListMySessions(ctx, e.alice); len(ss) != 0 {
		t.Fatalf("learning left sessions: %+v", ss)
	}
	if o, _ := e.svc.HarnessOptions(ctx, e.bob); len(o) != 0 {
		t.Fatalf("bob sees alice's options: %v", o)
	}
}

func TestLearnHarnessOptionsRefuses(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.echoHarness(t)
	e.environment(t, e.alice, "myapp")
	t.Cleanup(e.svc.Shutdown)

	for _, id := range []string{"nope", "gh", "codex", "claude"} { // unknown, no agent, not signed in
		if err := e.svc.LearnHarnessOptions(ctx, e.alice, id, "myapp"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if err := e.svc.LearnHarnessOptions(ctx, e.alice, "echo", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing environment: %v", err)
	}

	// Every slot taken: nothing is stopped to make room.
	for range 2 {
		if _, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.LearnHarnessOptions(ctx, e.alice, "echo", "myapp"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	xs, _ := e.svc.Store.ListSandboxes(ctx, "alice")
	running := 0
	for _, x := range xs {
		if x.Status == store.SandboxRunning {
			running++
		}
	}
	if len(xs) != 2 || running != 2 {
		t.Fatalf("sandboxes %d, running %d", len(xs), running)
	}
	if o, _ := e.svc.HarnessOptions(ctx, e.alice); len(o) != 0 {
		t.Fatalf("learned without a slot: %v", o)
	}
}
