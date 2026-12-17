package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// fallbackEnv has a second echo agent, Echo Two.
func fallbackEnv(t *testing.T) *env {
	e, _ := workEnv(t)
	two := e.svc.Harnesses["echo"]
	two.ID, two.DisplayName = "echo2", "Echo Two"
	e.svc.Harnesses["echo2"] = two
	return e
}

// agents makes a fallback list without options.
func agents(ids ...string) []store.FallbackAgent {
	l := make([]store.FallbackAgent, len(ids))
	for i, id := range ids {
		l[i] = store.FallbackAgent{ID: id}
	}
	return l
}

func names(l []store.FallbackAgent) string {
	ids := make([]string, len(l))
	for i, f := range l {
		ids[i] = f.ID
	}
	return strings.Join(ids, ",")
}

// allow answers the next permission request of a session.
func allow(t *testing.T, e *env, id string, after int64) {
	t.Helper()
	ev, _ := waitEvent(t, e.svc, e.alice, id, after, proto.KindPermissionReq)
	var perm proto.PermissionRequestedPayload
	_ = json.Unmarshal(ev.Payload, &perm)
	if err := e.svc.ResolvePermission(context.Background(), e.alice, id, proto.PermissionReq{RequestID: perm.RequestID, OptionID: perm.Options[0].OptionID}); err != nil {
		t.Fatal(err)
	}
}

func TestFallbackSetting(t *testing.T) {
	e := fallbackEnv(t)
	ctx := context.Background()
	if got, err := e.svc.GetFallback(ctx, e.alice); err != nil || got.On || len(got.Agents) != 0 {
		t.Fatalf("by default sessions wait: %v %v", got, err)
	}
	for _, bad := range [][]store.FallbackAgent{agents("nope"), agents("gh"), agents("echo2", "echo2"), {{ID: "echo2", Config: map[string]string{"model": ""}}}} {
		if _, err := e.svc.SetFallback(ctx, e.alice, store.Fallback{On: true, Agents: bad}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	set := []store.FallbackAgent{{ID: "echo2", Config: map[string]string{"model": "large"}}, {ID: "echo"}}
	if got, err := e.svc.SetFallback(ctx, e.alice, store.Fallback{On: true, Agents: set}); err != nil || !got.On || names(got.Agents) != "echo2,echo" || got.Agents[0].Config["model"] != "large" {
		t.Fatalf("set: %v %v", got, err)
	}
	// Waiting keeps the list for later.
	if got, err := e.svc.SetFallback(ctx, e.alice, store.Fallback{Agents: set}); err != nil || got.On || names(got.Agents) != "echo2,echo" {
		t.Fatalf("wait: %v %v", got, err)
	}
	if _, ok := e.svc.fallbackAgent(ctx, "alice", "echo"); ok {
		t.Fatal("continued while set to wait")
	}
	if got, _ := e.svc.GetFallback(ctx, e.bob); len(got.Agents) != 0 {
		t.Fatalf("bob got alice's list: %v", got)
	}
	if _, err := e.svc.GetFallback(ctx, nil); err == nil {
		t.Fatal("no user")
	}
}

func TestFallbackAfterLimit(t *testing.T) {
	e := fallbackEnv(t)
	ctx := context.Background()
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindTurnCompleted)
	waitStatus(t, e, s.ID, store.SessionIdle)

	// Without a list the session waits, and shows the agent's own error.
	if err := e.svc.Prompt(ctx, e.alice, s.ID, "use up the limit first"); err != nil {
		t.Fatal(err)
	}
	ev, _ := waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindTurnFailed)
	var turn proto.TurnPayload
	if json.Unmarshal(ev.Payload, &turn); turn.Code != -32003 || turn.Error != "You've hit your 5-hour limit." {
		t.Fatalf("failed turn: %s", ev.Payload)
	}
	if got := waitStatus(t, e, s.ID, store.SessionIdle); got.HarnessID != "echo" {
		t.Fatalf("switched without a list: %s", got.HarnessID)
	}
	if label, out := e.svc.usedUp(ctx, e.alice.ID, "echo"); !out || label != "5-hour limit" {
		t.Fatalf("the used-up limit was not kept: %q %v", label, out)
	}

	// What follows a turn runs on its own: let it see no list.
	time.Sleep(300 * time.Millisecond)

	// With one, a message switches first: no turn is lost.
	if _, err := e.svc.SetFallback(ctx, e.alice, store.Fallback{On: true, Agents: []store.FallbackAgent{{ID: "echo2", Config: map[string]string{"model": "large"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Prompt(ctx, e.alice, s.ID, "carry on"); err != nil {
		t.Fatal(err)
	}
	sw, _ := waitEvent(t, e.svc, e.alice, s.ID, ev.ID, proto.KindAgentSwitched)
	var why proto.AgentSwitchedPayload
	if json.Unmarshal(sw.Payload, &why); why != (proto.AgentSwitchedPayload{From: "echo", To: "echo2", Reason: "limit", Limit: "5-hour limit"}) {
		t.Fatalf("switch: %s", sw.Payload)
	}
	allow(t, e, s.ID, sw.ID)
	msg, _ := waitEvent(t, e.svc, e.alice, s.ID, sw.ID, proto.KindAgentMessage)
	if !strings.Contains(string(msg.Payload), "cot-handover") || !strings.Contains(string(msg.Payload), "carry on") {
		t.Fatalf("Echo Two got: %s", msg.Payload)
	}
	// It runs on the model chosen for it.
	if got, _ := e.svc.Store.GetSession(ctx, s.ID); got.Picks["model"] != "large" {
		t.Fatalf("picks after the switch: %v", got.Picks)
	}
}

func TestFallbackRetriesFailedTurn(t *testing.T) {
	e := fallbackEnv(t)
	ctx := context.Background()
	if _, err := e.svc.SetFallback(ctx, e.alice, store.Fallback{On: true, Agents: agents("echo", "echo2")}); err != nil {
		t.Fatal(err)
	}
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "use up the limit now"})
	if err != nil {
		t.Fatal(err)
	}
	sw, _ := waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindAgentSwitched)
	var why proto.AgentSwitchedPayload
	if json.Unmarshal(sw.Payload, &why); why != (proto.AgentSwitchedPayload{From: "echo", To: "echo2", Reason: "limit", Limit: "5-hour limit", Resent: true}) {
		t.Fatalf("switch: %s", sw.Payload)
	}
	allow(t, e, s.ID, sw.ID)
	msg, seen := waitEvent(t, e.svc, e.alice, s.ID, sw.ID, proto.KindAgentMessage)
	if !strings.Contains(string(msg.Payload), "cot-handover") || !strings.Contains(string(msg.Payload), "use up the limit now") {
		t.Fatalf("Echo Two got: %s", msg.Payload)
	}
	for _, ev := range seen {
		if ev.Kind == proto.KindUserMessage {
			t.Fatalf("the message is in the thread twice: %s", ev.Payload)
		}
	}
	waitEvent(t, e.svc, e.alice, s.ID, msg.ID, proto.KindTurnCompleted)
	if got := waitStatus(t, e, s.ID, store.SessionIdle); got.HarnessID != "echo2" {
		t.Fatalf("agent: %s", got.HarnessID)
	}

	// A new session with the used-up agent starts with the fallback.
	n, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if n.HarnessID != "echo2" || n.ModeID != "" {
		t.Fatalf("new session: %s %q", n.HarnessID, n.ModeID)
	}
}

func TestLimitFailure(t *testing.T) {
	for msg, want := range map[string]bool{
		"You've hit your usage limit. Upgrade to Pro or try again at 3:00 PM.": true,
		"Claude AI usage limit reached|1767225600":                             true,
		"5-hour limit reached ∙ resets 3pm":                                    true,
		"RESOURCE_EXHAUSTED: Quota exceeded for quota metric":                  true,
		"rate limit: too many requests, retry in 2s":                           false,
		"Internal error": false,
	} {
		if got := limitFailure(proto.TurnPayload{Error: msg}); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
	if !limitFailure(proto.TurnPayload{Code: -32003, Error: "Quota exceeded"}) {
		t.Error("the ACP quota error")
	}
}

// An agent is used up only when none of its pools can serve it.
func TestUsedUpPools(t *testing.T) {
	e := fallbackEnv(t)
	ctx := context.Background()
	soon := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	plan := func(pct int) string {
		return `{"poolId":"plan","label":"Plan usage","state":"available","meters":[{"meterId":"five_hour","label":"5-hour limit","usedPercent":` +
			strconv.Itoa(pct) + `,"resetsAt":"` + soon + `","status":"ok"},{"meterId":"seven_day","label":"Weekly limit","usedPercent":66,"resetsAt":"` + soon + `","status":"ok"}]}`
	}
	extra := func(state, status string) string {
		return `{"poolId":"extra_usage","label":"Extra usage","state":"` + state + `","meters":[{"meterId":"monthly_cap","label":"Monthly spend limit","status":"` + status + `"}]}`
	}
	for _, c := range []struct {
		name, pools, label string
	}{
		// What Claude Code reported when Cot wrongly switched away from it.
		{"plan left, extra usage spent", plan(12) + "," + extra("exhausted", "exceeded"), ""},
		{"plan spent, extra usage left", plan(100) + "," + extra("available", "ok"), ""},
		{"plan spent, extra usage off", plan(100) + "," + extra("unavailable", "ok"), "5-hour limit"},
		{"both spent", plan(100) + "," + extra("exhausted", "exceeded"), "5-hour limit"},
		{"plan left", plan(50), ""},
	} {
		if err := e.svc.Store.SetAgentQuota(ctx, e.alice.ID, "echo", json.RawMessage("["+c.pools+"]")); err != nil {
			t.Fatal(err)
		}
		if label, out := e.svc.usedUp(ctx, e.alice.ID, "echo"); label != c.label || out != (c.label != "") {
			t.Errorf("%s: %q %v", c.name, label, out)
		}
	}
}
