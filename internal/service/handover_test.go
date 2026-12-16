package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// lastReply sends a message and returns the agent's reply.
func lastReply(t *testing.T, e *env, id, text string) string {
	t.Helper()
	ctx := context.Background()
	evs, _ := e.svc.Store.ListSessionEvents(ctx, id, 0, 0)
	after := evs[len(evs)-1].ID
	if err := e.svc.Prompt(ctx, e.alice, id, text); err != nil {
		t.Fatal(err)
	}
	ev, _ := waitEvent(t, e.svc, e.alice, id, after, proto.KindAgentMessage)
	waitEvent(t, e.svc, e.alice, id, ev.ID, proto.KindTurnCompleted)
	waitStatus(t, e, id, store.SessionIdle)
	var p proto.TextPayload
	_ = json.Unmarshal(ev.Payload, &p)
	return p.Text
}

func TestSwitchAgent(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	two := e.svc.Harnesses["echo"]
	two.ID, two.DisplayName = "echo2", "Echo Two"
	e.svc.Harnesses["echo2"] = two

	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "build the first thing"})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindTurnCompleted)
	s = waitStatus(t, e, s.ID, store.SessionIdle)
	first := s.ProviderSessionID

	if _, err := e.svc.SwitchAgent(ctx, e.bob, s.ID, "echo2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob switched alice's agent: %v", err)
	}
	if _, err := e.svc.SwitchAgent(ctx, e.alice, s.ID, "gh"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a credential became the agent: %v", err)
	}
	busy := store.SessionRunning
	_ = e.svc.Store.UpdateSession(ctx, s.ID, store.SessionUpdate{Status: &busy})
	if _, err := e.svc.SwitchAgent(ctx, e.alice, s.ID, "echo2"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("switched during a turn: %v", err)
	}
	idle := store.SessionIdle
	_ = e.svc.Store.UpdateSession(ctx, s.ID, store.SessionUpdate{Status: &idle})

	got, err := e.svc.SwitchAgent(ctx, e.alice, s.ID, "echo2")
	if err != nil {
		t.Fatal(err)
	}
	if got.HarnessID != "echo2" || got.ProviderSessionID != "" || got.BriefAfter == nil || *got.BriefAfter != 0 {
		t.Fatalf("after the switch: %+v", got)
	}
	ev, _ := waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindAgentSwitched)
	var sw proto.AgentSwitchedPayload
	if json.Unmarshal(ev.Payload, &sw); sw.From != "echo" || sw.To != "echo2" || sw.Reason != "user" {
		t.Fatalf("switch event: %s", ev.Payload)
	}
	waitStatus(t, e, s.ID, store.SessionIdle)
	// Each agent has its own modes; the new one starts in its default.
	if err := e.svc.SetMode(ctx, e.alice, s.ID, "yolo"); err != nil {
		t.Fatal(err)
	}

	// A command does not take the summary along.
	if r := lastReply(t, e, s.ID, "/help"); strings.Contains(r, "cot-handover") {
		t.Fatalf("a command got the summary: %s", r)
	}
	r := lastReply(t, e, s.ID, "now the second thing")
	if !strings.Contains(r, "<cot-handover>") || !strings.Contains(r, "taking over") ||
		!strings.Contains(r, "User: build the first thing") || !strings.Contains(r, "now the second thing") {
		t.Fatalf("the new agent got: %s", r)
	}
	if r := lastReply(t, e, s.ID, "and a third"); strings.Contains(r, "cot-handover") {
		t.Fatalf("the summary came twice: %s", r)
	}

	// Back to the first agent: its own conversation, and only what it missed.
	got, err = e.svc.SwitchAgent(ctx, e.alice, s.ID, "echo")
	if err != nil {
		t.Fatal(err)
	}
	if got.ProviderSessionID != first || got.BriefAfter == nil || *got.BriefAfter == 0 {
		t.Fatalf("switching back: %+v (first conversation %q)", got, first)
	}
	waitStatus(t, e, s.ID, store.SessionIdle)
	// Echo cannot resume its conversation, so it gets all of it again.
	got, _ = e.svc.Store.GetSession(ctx, s.ID)
	if got.BriefAfter == nil || *got.BriefAfter != 0 {
		t.Fatalf("a new conversation gets the whole summary: %v", got.BriefAfter)
	}
	// One that resumed gets only what it missed: what came after it left.
	evs, _ := e.svc.Store.ListSessionEvents(ctx, s.ID, 0, 0)
	for _, ev := range evs {
		if ev.Kind == proto.KindAgentSwitched && strings.Contains(string(ev.Payload), `"to":"echo2"`) {
			got.BriefAfter = ptr(ev.ID - 1)
			break
		}
	}
	if b := e.svc.brief(ctx, got); !strings.Contains(b, "You worked on this session before. Since then Echo Two continued it") ||
		!strings.Contains(b, "follows.\n\nCot: Echo (test agent, no AI) handed the session to Echo Two.\nUser: /help\n") || !strings.Contains(b, "User: and a third") {
		t.Fatalf("summary for a returning agent: %s", b)
	}
	r = lastReply(t, e, s.ID, "back again")
	if !strings.Contains(r, "taking over this coding session from Echo Two") || !strings.Contains(r, "User: build the first thing") {
		t.Fatalf("the returning agent got: %s", r)
	}
	if a, _ := e.svc.ListAudit(ctx, e.admin, 50); !strings.Contains(auditKinds(a), "session.switch_agent") {
		t.Fatalf("no audit event: %s", auditKinds(a))
	}
}

func ptr[T any](v T) *T { return &v }

func auditKinds(a []*store.AuditEvent) string {
	var k []string
	for _, ev := range a {
		k = append(k, ev.Action)
	}
	return strings.Join(k, " ")
}

func TestEnsureAgentInstallsMissing(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	codex, _ := e.svc.Harnesses.Get("codex")
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)
	x, err := e.svc.Store.GetSandboxByID(ctx, s.SandboxID)
	if err != nil {
		t.Fatal(err)
	}
	installed, installs, fail := false, 0, false
	e.fr.ExecHook = func(_ string, req runner.ExecReq) (runner.ExecResult, error) {
		if req.Command[0] == "sh" {
			if installed {
				return runner.ExecResult{}, nil
			}
			return runner.ExecResult{Exit: 1}, nil
		}
		if req.Command[0] == "bash" && req.Command[3] == "codex" && req.Stdin != "" {
			installs++
			if fail {
				return runner.ExecResult{Exit: 1, Stderr: "npm: could not reach the registry"}, nil
			}
			installed = true
		}
		return runner.ExecResult{}, nil
	}
	var said []string
	say := func(m string) { said = append(said, m) }
	fail = true
	if err := e.svc.ensureAgent(ctx, x, codex, say); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "could not reach") {
		t.Fatalf("failed install: %v", err)
	}
	fail = false
	for range 2 {
		if err := e.svc.ensureAgent(ctx, x, codex, say); err != nil {
			t.Fatal(err)
		}
	}
	if installs != 2 || len(said) != 2 || said[0] != "Installing Codex…" {
		t.Fatalf("installs %d, said %q", installs, said)
	}
}
