package service

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp"
	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Fallback. When the plan limit of a session's agent runs out, the session
// can continue with the next agent in its owner's list that is signed in and
// has not run out itself. Cot switches before a message if the agent's last
// report says its limit is used up, and after a turn that failed on the limit,
// sending that turn's message again. Without a list, sessions wait.

// GetFallback returns the actor's fallback setting.
func (s *Service) GetFallback(ctx context.Context, actor *store.User) (store.Fallback, error) {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: ownerOf(actor)}); err != nil {
		return store.Fallback{}, err
	}
	f, err := s.Store.GetFallback(ctx, actor.ID)
	if f.Agents == nil {
		f.Agents = []store.FallbackAgent{}
	}
	return f, err
}

// SetFallback replaces the actor's fallback setting. Each agent may name
// option values to start with, such as a model; the agent checks them when
// it starts.
func (s *Service) SetFallback(ctx context.Context, actor *store.User, f store.Fallback) (store.Fallback, error) {
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: ownerOf(actor)}); err != nil {
		return store.Fallback{}, err
	}
	list := f.Agents
	if len(list) > 10 {
		return store.Fallback{}, invalid("list at most 10 agents")
	}
	ids := make([]string, len(list))
	for i, a := range list {
		if _, err := s.agentHarness(a.ID); err != nil {
			return store.Fallback{}, err
		}
		if slices.Contains(ids[:i], a.ID) {
			return store.Fallback{}, invalid("%s is in the list twice", a.ID)
		}
		ids[i] = a.ID
		if len(a.Config) > 5 {
			return store.Fallback{}, invalid("choose at most 5 options for %s", a.ID)
		}
		for k, v := range a.Config {
			if k == "" || len(k) > 100 || v == "" || len(v) > 200 {
				return store.Fallback{}, invalid("the options of %s are not valid", a.ID)
			}
		}
	}
	if err := s.Store.SetFallback(ctx, actor.ID, f); err != nil {
		return store.Fallback{}, err
	}
	s.Audit.Record(ctx, actor.ID, "fallback.set", "user", actor.ID, map[string]any{"on": f.On, "agents": list})
	return s.GetFallback(ctx, actor)
}

func ownerOf(u *store.User) string {
	if u == nil {
		return ""
	}
	return u.ID
}

// limitWords is how agents without the ACP quota extension say that a limit
// ran out. A burst of requests (a plain rate limit) is not one.
var limitWords = regexp.MustCompile(`(?i)usage limit|limit (reached|exceeded)|hit your ([\w-]+ )?limit|quota exceeded|resource_exhausted`)

// limitFailure reports whether a failed turn ran into a plan limit.
func limitFailure(p proto.TurnPayload) bool {
	return p.Code == acp.CodeQuotaExceeded || limitWords.MatchString(p.Error)
}

// quotaMeter is the part of an ACP quota meter that says whether it ran out.
type quotaMeter struct {
	MeterID     string   `json:"meterId"`
	Label       string   `json:"label"`
	UsedPercent *float64 `json:"usedPercent"`
	ResetsAt    string   `json:"resetsAt"`
	Status      string   `json:"status"`
}

// usedUp returns the limit of a user's agent that is used up for now, by its
// last report: "" and false if there is none. An agent reports a pool per way
// it can be paid for, such as its plan and extra usage beyond the plan; it is
// used up only when none of them can serve it.
func (s *Service) usedUp(ctx context.Context, userID, harnessID string) (string, bool) {
	qs, err := s.Store.ListAgentQuotas(ctx, userID)
	if err != nil || qs[harnessID] == nil {
		return "", false
	}
	var pools []struct {
		Label  string       `json:"label"`
		State  string       `json:"state"`
		Meters []quotaMeter `json:"meters"`
	}
	if json.Unmarshal(qs[harnessID].Pools, &pools) != nil {
		return "", false
	}
	updated, _ := time.Parse(time.RFC3339Nano, qs[harnessID].UpdatedAt)
	// A limit that says when it resets is used up until then; one that does
	// not, for a few hours after the report.
	current := func(m quotaMeter) bool {
		if t, err := time.Parse(time.RFC3339, m.ResetsAt); err == nil {
			return time.Now().Before(t)
		}
		return m.ResetsAt == "" && time.Since(updated) < 5*time.Hour
	}
	label := ""
	for _, p := range pools {
		if p.State == "unavailable" {
			continue // not set up, such as extra usage that is off
		}
		out := ""
		for _, m := range p.Meters {
			if (m.Status == "exceeded" || m.UsedPercent != nil && *m.UsedPercent >= 100) && current(m) {
				out = m.Label
				break
			}
		}
		if out == "" && p.State == "exhausted" && time.Since(updated) < 5*time.Hour {
			out = p.Label
		}
		if out == "" {
			return "", false // this pool still serves the agent
		}
		if label == "" {
			label = out
		}
	}
	return label, label != ""
}

// limitLabel names the limit a failed turn ran into, from the error's data
// or the agent's last report.
func (s *Service) limitLabel(ctx context.Context, userID, harnessID string, data json.RawMessage) string {
	var d struct {
		MeterID string `json:"meterId"`
	}
	_ = json.Unmarshal(data, &d)
	if qs, err := s.Store.ListAgentQuotas(ctx, userID); err == nil && qs[harnessID] != nil && d.MeterID != "" {
		var pools []struct {
			Meters []quotaMeter `json:"meters"`
		}
		_ = json.Unmarshal(qs[harnessID].Pools, &pools)
		for _, p := range pools {
			for _, m := range p.Meters {
				if m.MeterID == d.MeterID && m.Label != "" {
					return m.Label
				}
			}
		}
	}
	label, _ := s.usedUp(ctx, userID, harnessID)
	return label
}

// signedIn reports whether a user can run an agent without signing in first.
func (s *Service) signedIn(ctx context.Context, userID string, h harness.Harness) bool {
	if h.Strategy == harness.None || h.Optional {
		return true
	}
	conns, err := s.Store.ListAuthConnections(ctx, userID)
	return err == nil && slices.ContainsFunc(conns, func(c *store.AuthConnection) bool { return c.HarnessID == h.ID })
}

// fallback is the agent that continues a session, and the option values it
// starts with.
type fallback struct {
	harness.Harness
	config map[string]string
}

// fallbackAgent picks the agent that continues for a user's agent current:
// the first in their list that is signed in and has not run out itself.
func (s *Service) fallbackAgent(ctx context.Context, userID, current string) (fallback, bool) {
	set, err := s.Store.GetFallback(ctx, userID)
	if err != nil || !set.On {
		return fallback{}, false
	}
	for _, f := range set.Agents {
		h, err := s.agentHarness(f.ID)
		if err != nil || f.ID == current || !s.signedIn(ctx, userID, h) {
			continue
		}
		if _, out := s.usedUp(ctx, userID, f.ID); !out {
			return fallback{h, f.Config}, true
		}
	}
	return fallback{}, false
}

// switchToFallback switches session e to agent f with its chosen options,
// which win over what the agent had before in this session.
func (s *Service) switchToFallback(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session, f fallback, why proto.AgentSwitchedPayload) error {
	if err := s.switchLocked(ctx, owner, x, e, f.ID, why); err != nil {
		return err
	}
	if len(f.config) == 0 {
		return nil
	}
	n, err := s.Store.GetSession(ctx, e.ID)
	if err != nil {
		return err
	}
	picks := map[string]string{}
	for k, v := range n.Picks {
		picks[k] = v
	}
	for k, v := range f.config {
		picks[k] = v
	}
	return s.Store.UpdateSession(ctx, e.ID, store.SessionUpdate{Picks: picks})
}

// avoidLimit switches session e to a fallback agent before a message if its
// agent's limit is used up. It returns the session as it is now. The caller
// holds the workspace lock.
func (s *Service) avoidLimit(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) *store.Session {
	if e.Status == store.SessionStarting {
		return e
	}
	label, out := s.usedUp(ctx, owner.ID, e.HarnessID)
	if !out {
		return e
	}
	h, ok := s.fallbackAgent(ctx, owner.ID, e.HarnessID)
	if !ok {
		return e
	}
	if err := s.switchToFallback(ctx, owner, x, e, h, proto.AgentSwitchedPayload{Reason: "limit", Limit: label}); err != nil {
		s.Log.Warn("switch to fallback agent", "session", e.ID, "err", err)
		return e
	}
	if n, err := s.Store.GetSession(ctx, e.ID); err == nil {
		return n
	}
	return e
}

// retryElsewhere continues session e with a fallback agent after a turn that
// failed on its agent's limit, and sends that turn's message again. It
// reports whether it took over. The caller holds the workspace lock.
func (s *Service) retryElsewhere(ctx context.Context, e *store.Session, p proto.TurnPayload) bool {
	if !limitFailure(p) {
		return false
	}
	h, ok := s.fallbackAgent(ctx, e.OwnerUserID, e.HarnessID)
	if !ok {
		return false
	}
	m, ok := s.lastMessage(ctx, e.ID)
	if !ok {
		return false
	}
	owner, err := s.Store.GetUser(ctx, e.OwnerUserID)
	if err != nil {
		return false
	}
	x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
	if err != nil {
		return false
	}
	why := proto.AgentSwitchedPayload{Reason: "limit", Limit: s.limitLabel(ctx, owner.ID, e.HarnessID, p.Data), Resent: true}
	if err := s.switchToFallback(ctx, owner, x, e, h, why); err != nil {
		s.Log.Warn("switch to fallback agent", "session", e.ID, "err", err)
		return false
	}
	if e, err = s.Store.GetSession(ctx, e.ID); err == nil {
		s.setSessionStatus(ctx, e.ID, store.SessionStarting)
		if err = s.ensureRunning(ctx, owner, x); err == nil {
			err = s.launch(ctx, owner, x, e)
		}
	}
	if err == nil {
		if e, err = s.Store.GetSession(ctx, e.ID); err == nil {
			err = s.send(ctx, x, e, m, false)
		}
	}
	if err != nil {
		s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: "Could not continue with " + h.DisplayName + ": " + errText(err), Level: "error"})
	}
	return true
}

// lastMessage is the user's last message in a session, to send it again.
func (s *Service) lastMessage(ctx context.Context, sessionID string) (store.QueuedMessage, bool) {
	evs, err := s.Store.ListSessionEvents(ctx, sessionID, 0, 0)
	if err != nil {
		return store.QueuedMessage{}, false
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind != proto.KindUserMessage {
			continue
		}
		var u userMessage
		if json.Unmarshal(evs[i].Payload, &u) != nil {
			return store.QueuedMessage{}, false
		}
		return store.QueuedMessage{ID: "q" + ident.Random(8), Text: u.Text, Images: u.Images}, true
	}
	return store.QueuedMessage{}, false
}

func errText(err error) string {
	t := err.Error()
	if p := ErrInvalid.Error() + ": "; len(t) > len(p) && t[:len(p)] == p {
		return t[len(p):]
	}
	return t
}
