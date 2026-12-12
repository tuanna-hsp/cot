package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sugetek/twinbox/internal/acp/echo"
	"github.com/sugetek/twinbox/internal/proto"
	"github.com/sugetek/twinbox/internal/store"
)

// The test binary doubles as the echo harness for the fake runner's agent.
func TestMain(m *testing.M) {
	if os.Getenv("TWINBOX_TEST_ECHO") == "1" {
		_ = echo.Serve(os.Stdin, os.Stdout, time.Millisecond)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func (e *env) echoHarness(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.fr.HarnessCommand = []string{exe}
	e.fr.HarnessEnv = map[string]string{"TWINBOX_TEST_ECHO": "1"}
}

// waitEvent follows a session's stream until an event of kind arrives.
func waitEvent(t *testing.T, svc *Service, u *store.User, id string, after int64, kind string) (*store.SessionEvent, []*store.SessionEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	backlog, ch, stop, err := svc.SessionStream(ctx, u, id, after)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var seen []*store.SessionEvent
	last := after
	for _, ev := range backlog {
		seen = append(seen, ev)
		last = ev.ID
		if ev.Kind == kind {
			return ev, seen
		}
	}
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("stream closed")
			}
			if ev.ID != 0 && ev.ID <= last {
				continue
			}
			if ev.ID != 0 {
				seen = append(seen, ev)
				last = ev.ID
			}
			if ev.Kind == kind && ev.ID != 0 {
				return ev, seen
			}
		case <-ctx.Done():
			var k []string
			for _, ev := range seen {
				k = append(k, ev.Kind)
			}
			t.Fatalf("timed out waiting for %s; saw %s", kind, strings.Join(k, " "))
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	e := setup(t)
	e.echoHarness(t)
	ctx := context.Background()
	e.template(t, e.alice, "myapp")
	x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Template: "myapp", Name: "work"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.svc.Shutdown()

	if _, err := e.svc.CreateSession(ctx, e.alice, "work", CreateSessionReq{Harness: "gh"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credential-only harness started: %v", err)
	}
	sess, err := e.svc.CreateSession(ctx, e.alice, "work", CreateSessionReq{Harness: "echo"})
	if err != nil {
		t.Fatal(err)
	}

	// Bob can neither see nor drive Alice's session.
	if _, err := e.svc.GetSession(ctx, e.bob, sess.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob read alice's session: %v", err)
	}
	if err := e.svc.Prompt(ctx, e.bob, sess.ID, "hi"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob prompted alice's session: %v", err)
	}
	if _, _, _, err := e.svc.SessionStream(ctx, e.bob, sess.ID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob streamed alice's session: %v", err)
	}

	// Prompt waits for the agent to start, then the turn asks for permission.
	if err := e.svc.Prompt(ctx, e.alice, sess.ID, "hello there"); err != nil {
		t.Fatal(err)
	}
	ev, _ := waitEvent(t, e.svc, e.alice, sess.ID, 0, proto.KindPermissionReq)
	if got, _ := e.svc.GetSession(ctx, e.alice, sess.ID); got.Status != store.SessionWaiting || got.Title != "hello there" {
		t.Fatalf("session after permission request: %+v", got)
	}
	var perm proto.PermissionRequestedPayload
	_ = json.Unmarshal(ev.Payload, &perm)
	if err := e.svc.ResolvePermission(ctx, e.alice, sess.ID, proto.PermissionReq{RequestID: perm.RequestID, OptionID: perm.Options[0].OptionID}); err != nil {
		t.Fatal(err)
	}
	done, seen := waitEvent(t, e.svc, e.alice, sess.ID, ev.ID, proto.KindTurnCompleted)
	var kinds []string
	for _, ev := range seen {
		kinds = append(kinds, ev.Kind)
	}
	if !strings.Contains(strings.Join(kinds, " "), proto.KindAgentMessage) {
		t.Fatalf("no agent message: %v", kinds)
	}
	// The stored history starts with the user's message.
	all, _ := e.svc.Store.ListSessionEvents(ctx, sess.ID, 0, 0)
	userIdx := -1
	for i, ev := range all {
		if ev.Kind == proto.KindUserMessage {
			userIdx = i
			break
		}
	}
	if userIdx < 0 || all[userIdx+1].Kind != proto.KindTurnStarted {
		t.Fatalf("history order: user message at %d", userIdx)
	}
	time.Sleep(100 * time.Millisecond)
	if got, _ := e.svc.GetSession(ctx, e.alice, sess.ID); got.Status != store.SessionIdle || got.ModeID != "ask" {
		t.Fatalf("session after turn: %+v", got)
	}

	// Mode switch is recorded.
	if err := e.svc.SetMode(ctx, e.alice, sess.ID, "yolo"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, e.svc, e.alice, sess.ID, done.ID, proto.KindModeChanged)

	// Stopping the sandbox ends the session; prompting after a restart
	// starts a new harness process in the same thread.
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "work", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.GetSession(ctx, e.alice, sess.ID); got.Status != store.SessionEnded {
		t.Fatalf("after stop: %s", got.Status)
	}
	if err := e.svc.Prompt(ctx, e.alice, sess.ID, "more"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("prompt in stopped sandbox: %v", err)
	}
	if _, err := e.svc.SetSandboxRunning(ctx, e.alice, "work", true); err != nil {
		t.Fatal(err)
	}
	last, _ := e.svc.Store.ListSessionEvents(ctx, sess.ID, 0, 0)
	if err := e.svc.Prompt(ctx, e.alice, sess.ID, "more"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, e.svc, e.alice, sess.ID, last[len(last)-1].ID, proto.KindPermissionReq)

	// Deleting the sandbox deletes its sessions.
	if err := e.svc.DeleteSandbox(ctx, e.alice, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Store.GetSession(ctx, sess.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session survived its sandbox: %v", err)
	}
	_ = x
}
