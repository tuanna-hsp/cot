package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestAutomations(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	req := func(mod func(*AutomationReq)) AutomationReq {
		r := AutomationReq{Name: "Nightly", Schedule: "0 3 * * *", Timezone: "Europe/Berlin", Enabled: true,
			Spec: AutomationSpec{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "Update the dependencies"}}
		if mod != nil {
			mod(&r)
		}
		return r
	}
	for what, r := range map[string]AutomationReq{
		"no name":          req(func(r *AutomationReq) { r.Name = " " }),
		"not cron":         req(func(r *AutomationReq) { r.Schedule = "every night" }),
		"every minute":     req(func(r *AutomationReq) { r.Schedule = "* * * * *" }),
		"twice an hour":    req(func(r *AutomationReq) { r.Schedule = "0,2 * * * *" }),
		"never":            req(func(r *AutomationReq) { r.Schedule = "0 0 30 2 *" }),
		"no such zone":     req(func(r *AutomationReq) { r.Timezone = "Mars/Olympus" }),
		"no task":          req(func(r *AutomationReq) { r.Spec.Prompt = "  " }),
		"no environment":   req(func(r *AutomationReq) { r.Spec.Environment = "nope" }),
		"not an agent":     req(func(r *AutomationReq) { r.Spec.Harness = "gh" }),
		"not connected":    req(func(r *AutomationReq) { r.Spec.Harness = "claude" }),
		"bad repository":   req(func(r *AutomationReq) { r.Spec.Repos = []RepoPick{{Repo: "git@evil:x/y"}} }),
		"name with a line": req(func(r *AutomationReq) { r.Name = "a\nb" }),
	} {
		if _, err := e.svc.CreateAutomation(ctx, e.alice, r); err == nil {
			t.Errorf("%s: created", what)
		}
	}

	a, err := e.svc.CreateAutomation(ctx, e.alice, req(nil))
	if err != nil {
		t.Fatal(err)
	}
	next, _ := time.Parse(time.RFC3339, a.NextRunAt)
	berlin, _ := time.LoadLocation("Europe/Berlin")
	if next.Before(time.Now()) || next.In(berlin).Hour() != 3 || next.In(berlin).Minute() != 0 {
		t.Fatalf("next run %s", a.NextRunAt)
	}

	// Others cannot see or touch it.
	if list, _ := e.svc.ListAutomations(ctx, e.bob); len(list) != 0 {
		t.Fatal("bob sees alice's automation")
	}
	if _, err := e.svc.RunAutomation(ctx, e.bob, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob ran it: %v", err)
	}
	if _, err := e.svc.UpdateAutomation(ctx, e.bob, a.ID, req(nil)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob changed it: %v", err)
	}
	if err := e.svc.DeleteAutomation(ctx, e.admin, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an admin deleted it: %v", err)
	}

	// A run is a normal session of alice's, with the task as its first message.
	run, err := e.svc.RunAutomation(ctx, e.alice, a.ID)
	if err != nil || run.Error != "" || run.SessionID == "" || run.Trigger != "manual" {
		t.Fatalf("%+v %v", run, err)
	}
	// Its first turn ends before it is marked waiting, or the turn's end
	// would set it idle again.
	waitEvent(t, e.svc, e.alice, run.SessionID, 0, proto.KindTurnCompleted)
	s := waitStatus(t, e, run.SessionID, store.SessionIdle)
	if s.OwnerUserID != e.alice.ID || s.Title != "Nightly" {
		t.Fatalf("session %+v", s)
	}
	// One that waits for alice holds back the next.
	e.svc.setSessionStatus(ctx, run.SessionID, store.SessionWaiting)
	if r, _ := e.svc.RunAutomation(ctx, e.alice, a.ID); r.SessionID != "" || !strings.Contains(r.Error, "still going") {
		t.Fatalf("ran beside a waiting run: %+v", r)
	}
	e.svc.setSessionStatus(ctx, run.SessionID, store.SessionIdle)

	// Due runs start once; late ones are skipped.
	due := func(ago time.Duration) {
		t.Helper()
		x, _ := e.svc.Store.GetAutomation(ctx, a.ID)
		x.NextRunAt = time.Now().Add(-ago).UTC().Format(time.RFC3339)
		if err := e.svc.Store.PutAutomation(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	runs := func() []RunView {
		list, _ := e.svc.ListAutomations(ctx, e.alice)
		return list[0].Runs
	}
	due(time.Minute)
	e.svc.RunDueAutomations(ctx)
	e.svc.RunDueAutomations(ctx) // already claimed
	var r RunView
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if r = runs()[0]; r.Trigger == "schedule" {
			break
		}
	}
	if r.Trigger != "schedule" || r.SessionID == "" || r.Error != "" || len(runs()) != 3 {
		t.Fatalf("scheduled run %+v of %d", r, len(runs()))
	}
	if x, _ := e.svc.Store.GetAutomation(ctx, a.ID); x.NextRunAt <= time.Now().UTC().Format(time.RFC3339) {
		t.Fatalf("the next run did not move on: %s", x.NextRunAt)
	}
	waitStatus(t, e, r.SessionID, store.SessionIdle)
	due(time.Hour)
	e.svc.RunDueAutomations(ctx)
	if r := runs()[0]; r.SessionID != "" || !strings.Contains(r.Error, "not running") {
		t.Fatalf("late run %+v", r)
	}

	// A run that cannot start says why.
	x, _ := e.svc.Store.GetAutomation(ctx, a.ID)
	x.Spec, _ = json.Marshal(AutomationSpec{Environment: "gone", Harness: "echo", Prompt: "x"})
	_ = e.svc.Store.PutAutomation(ctx, x)
	if r, _ := e.svc.RunAutomation(ctx, e.alice, a.ID); r.SessionID != "" || r.Error == "" {
		t.Fatalf("broken run %+v", r)
	}

	// Paused: no next run.
	p, err := e.svc.UpdateAutomation(ctx, e.alice, a.ID, req(func(r *AutomationReq) { r.Enabled = false }))
	if err != nil || p.NextRunAt != "" || p.Enabled {
		t.Fatalf("%+v %v", p, err)
	}
	if err := e.svc.DeleteAutomation(ctx, e.alice, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Store.GetSession(ctx, run.SessionID); err != nil {
		t.Fatal("deleting the automation deleted its sessions")
	}
}

func TestPreviewSchedule(t *testing.T) {
	e := setup(t)
	p, err := e.svc.PreviewSchedule(context.Background(), e.alice, "30 9 * * mon", "Asia/Ho_Chi_Minh")
	if err != nil || len(p.Next) != 3 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, n := range p.Next {
		if !strings.HasSuffix(n, "T09:30:00+07:00") {
			t.Fatalf("%v", p.Next)
		}
	}
}
