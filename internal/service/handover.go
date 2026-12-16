package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Handover. A session can continue with another agent. The new agent starts in
// the same sandbox, so the files and git history are as the last one left
// them, but it cannot read the last one's conversation: with the next message
// it gets a summary of the session's events that it has not seen. An agent
// that comes back resumes its own conversation and gets only what it missed.

// SwitchAgent makes another agent continue a session. Only an agent that is
// not working can be replaced.
func (s *Service) SwitchAgent(ctx context.Context, actor *store.User, id, to string) (*store.Session, error) {
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	h, err := s.agentHarness(to)
	if err != nil {
		return nil, err
	}
	if err := s.checkConnected(ctx, actor, h); err != nil {
		return nil, err
	}
	unlock := s.lockWorkspace(x.ID)
	defer unlock()
	if e, err = s.Store.GetSession(ctx, e.ID); err != nil {
		return nil, err
	}
	if e.HarnessID == h.ID {
		return e, nil
	}
	switch e.Status {
	case store.SessionStarting:
		return nil, invalid("the session is still starting; switch agents once it is ready")
	case store.SessionRunning, store.SessionWaiting:
		return nil, invalid("stop the turn to switch agents")
	}
	if err := s.switchLocked(ctx, actor, x, e, h.ID, proto.AgentSwitchedPayload{Reason: "user"}); err != nil {
		return nil, err
	}
	if x.Status != store.SandboxRunning {
		return s.Store.GetSession(ctx, e.ID) // it starts with the next message
	}
	// Start it now, so that its models and modes can be picked before the
	// next message. Installing it can take a minute.
	s.setSessionStatus(ctx, e.ID, store.SessionStarting)
	go s.relaunch(context.WithoutCancel(ctx), actor, x, e.ID)
	return s.Store.GetSession(ctx, e.ID)
}

// switchLocked stops session e's agent and makes agent to continue it. The
// session is ended then: the caller starts the new agent. The caller holds the
// workspace lock.
func (s *Service) switchLocked(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session, to string, why proto.AgentSwitchedPayload) error {
	if e.Status != store.SessionEnded {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.agentDo(sctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/stop", nil, nil)
		cancel()
		var ae *agentError
		if err != nil && (!errors.As(err, &ae) || ae.Code != http.StatusNotFound) {
			s.Log.Warn("stop agent for switch", "session", e.ID, "err", err)
		}
		s.stopPump(e.ID, 4*time.Second)
	}
	if err := s.Store.SwitchSessionAgent(ctx, e.ID, to); err != nil {
		return err
	}
	why.From, why.To = e.HarnessID, to
	s.record(ctx, e.ID, proto.KindAgentSwitched, why)
	s.Audit.Record(ctx, owner.ID, "session.switch_agent", "session", e.ID, map[string]any{"from": why.From, "to": to, "reason": why.Reason})
	s.setSessionStatus(ctx, e.ID, store.SessionEnded)
	return nil
}

// relaunch starts the agent of a session that is marked as starting.
func (s *Service) relaunch(ctx context.Context, owner *store.User, x *store.Sandbox, id string) {
	defer s.lockWorkspace(x.ID)()
	e, err := s.Store.GetSession(ctx, id)
	if err != nil || e.Status != store.SessionStarting {
		return // deleted or stopped meanwhile
	}
	err = s.ensureRunning(ctx, owner, x)
	if err == nil {
		err = s.launch(ctx, owner, x, e)
	}
	if err != nil {
		s.setSessionStatus(ctx, id, store.SessionEnded)
		s.record(ctx, id, proto.KindSystemNotice, proto.TextPayload{Text: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "), Level: "error"})
	}
}

// ensureAgent installs a session's agent in its sandbox if it is missing
// there: the sandbox came from a build made for another agent.
func (s *Service) ensureAgent(ctx context.Context, x *store.Sandbox, h harness.Harness, say func(string)) error {
	if !h.Installable() || len(h.ACPCommand) == 0 {
		return nil
	}
	// Not 127, which Incus reports as an error of its own.
	res, err := s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{Command: []string{"sh", "-c", `command -v "$1" >/dev/null || exit 1`, "sh", h.ACPCommand[0]}})
	if err != nil {
		return fmt.Errorf("look for %s: %w", h.DisplayName, err)
	}
	if res.Exit == 0 {
		return nil
	}
	say("Installing " + h.DisplayName + "…")
	res, err = s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{Command: []string{"bash", "-s", "--", h.ID}, Stdin: harness.InstallScript, Cwd: "/root"})
	if err != nil {
		return fmt.Errorf("install %s: %w", h.DisplayName, err)
	}
	if res.Exit != 0 {
		hint := ""
		if policyOf(x).Restricted {
			hint = " The environment's network allowlist may block the download: start a new session with " + h.DisplayName + " instead."
		}
		return invalid("Installing %s in this session failed.%s %s", h.DisplayName, hint, tail(res.Stderr, 500))
	}
	return nil
}

// Limits of the summary a new agent gets, in bytes: the newest part is kept.
const (
	briefMax      = 40 << 10
	briefEntryMax = 4 << 10
	briefSteps    = 12
)

// brief summarizes the events of session e that its agent has not seen, for
// the agent's next message. It is "" if there are none.
func (s *Service) brief(ctx context.Context, e *store.Session) string {
	if e.BriefAfter == nil {
		return ""
	}
	evs, err := s.Store.ListSessionEvents(ctx, e.ID, *e.BriefAfter, 0)
	if err != nil {
		s.Log.Warn("handover summary", "session", e.ID, "err", err)
		return ""
	}
	name := func(id string) string {
		if h, err := s.Harnesses.Get(id); err == nil {
			return h.DisplayName
		}
		return id
	}
	cur := ""
	others := []string{}
	for _, ev := range evs {
		var p proto.AgentSwitchedPayload
		if ev.Kind == proto.KindAgentSwitched && json.Unmarshal(ev.Payload, &p) == nil {
			if cur == "" {
				cur = p.From
			}
			if p.From != e.HarnessID && !slices.Contains(others, name(p.From)) {
				others = append(others, name(p.From))
			}
		}
	}
	var entries, steps []string
	plan := ""
	endSteps := func() {
		if len(steps) == 0 {
			return
		}
		line := "  Steps: " + strings.Join(steps[:min(len(steps), briefSteps)], "; ")
		if n := len(steps) - briefSteps; n > 0 {
			line += fmt.Sprintf("; and %d more", n)
		}
		entries = append(entries, line)
		steps = nil
	}
	add := func(who, text string) {
		endSteps()
		if text = strings.TrimSpace(text); text != "" {
			entries = append(entries, who+": "+clip(text, briefEntryMax))
		}
	}
	for _, ev := range evs {
		var t struct {
			Text    string            `json:"text"`
			Title   string            `json:"title"`
			Error   string            `json:"error"`
			From    string            `json:"from"`
			To      string            `json:"to"`
			Entries []json.RawMessage `json:"entries"`
		}
		_ = json.Unmarshal(ev.Payload, &t)
		switch ev.Kind {
		case proto.KindUserMessage:
			add("User", t.Text)
		case proto.KindAgentMessage:
			add(agentLabel(name(cur)), t.Text)
		case proto.KindToolStart:
			if t.Title != "" {
				steps = append(steps, strings.Join(strings.Fields(t.Title), " "))
			}
		case proto.KindTurnFailed:
			add("Error", t.Error)
		case proto.KindAgentPlan:
			plan = planText(t.Entries)
		case proto.KindAgentSwitched:
			if t.To != e.HarnessID {
				add("Cot", name(t.From)+" handed the session to "+name(t.To)+".")
			}
			cur = t.To
		}
	}
	endSteps()
	if len(entries) == 0 {
		return ""
	}
	if plan != "" {
		entries = append(entries, "Latest plan:\n"+clip(plan, briefEntryMax))
	}
	body, size, cut := []string{}, 0, false
	for i := len(entries) - 1; i >= 0; i-- {
		if size += len(entries[i]) + 1; size > briefMax {
			cut = true
			break
		}
		body = append(body, entries[i])
	}
	for i, j := 0, len(body)-1; i < j; i, j = i+1, j-1 {
		body[i], body[j] = body[j], body[i]
	}
	if cut {
		body = append([]string{"(Earlier parts of the conversation are left out.)"}, body...)
	}
	who := "another agent"
	if len(others) > 0 {
		who = strings.Join(others, " and ")
	}
	intro := "You are taking over this coding session from " + who + ". The files and repositories are as it left them: check `git status` and `git log` to see its work. " +
		"Below is the conversation so far, oldest first; it may have stopped partway through a step. Continue from there and answer the user's message that follows."
	if *e.BriefAfter > 0 {
		intro = "You worked on this session before. Since then " + who + " continued it: check `git status` and `git log` for its changes. " +
			"Below is what happened since, oldest first. Continue from there and answer the user's message that follows."
	}
	return "<cot-handover>\n" + intro + "\n\n" + strings.Join(body, "\n") + "\n</cot-handover>"
}

func agentLabel(name string) string {
	if name == "" {
		return "Agent"
	}
	return "Agent (" + name + ")"
}

// planText renders ACP plan entries as a checklist.
func planText(entries []json.RawMessage) string {
	var b strings.Builder
	for _, raw := range entries {
		var p struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(raw, &p) != nil || p.Content == "" {
			continue
		}
		mark := "[ ]"
		switch p.Status {
		case "completed":
			mark = "[x]"
		case "in_progress":
			mark = "[~]"
		}
		fmt.Fprintf(&b, "%s %s\n", mark, p.Content)
	}
	return strings.TrimSpace(b.String())
}
