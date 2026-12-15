package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Egress profiles (FR-4.5) keep an environment's sessions to the hosts its
// maintainers allow, for instance for agents that run without asking. A
// sandbox takes its environment's profile each time it starts, so a change
// reaches new sessions, and paused ones when they resume.

// EgressReq is an environment's egress profile.
type EgressReq struct {
	Mode  string   `json:"mode"` // open | allowlist
	Allow []string `json:"allow"`
}

// SetEgress changes an environment's egress profile. It is not part of its
// builds: sessions get it when their sandbox starts.
func (s *Service) SetEgress(ctx context.Context, actor *store.User, name string, req EgressReq) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	if req.Mode != store.EgressOpen && req.Mode != store.EgressAllowlist {
		return nil, invalid("the egress mode must be %q or %q", store.EgressOpen, store.EgressAllowlist)
	}
	allow, err := egress.Normalize(req.Allow)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if err := s.Store.UpdateEnvironment(ctx, t.ID, actor.ID, store.EnvironmentUpdate{EgressMode: &req.Mode, EgressAllow: allow}); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "environment.egress", "environment", name, map[string]any{"mode": req.Mode, "allow": allow})
	return s.Store.GetEnvironment(ctx, t.ID)
}

// AgentEgress lists the hosts that every allowlist includes: those of the
// agents and of GitHub, whose credentials each sandbox gets.
func (s *Service) AgentEgress() []string {
	var out []string
	for _, h := range s.Harnesses.List() {
		for _, e := range h.Egress {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	slices.Sort(out)
	return out
}

// egressOf is the policy of an environment's sandboxes.
func (s *Service) egressOf(t *store.Environment) egress.Policy {
	if t.EgressMode != store.EgressAllowlist {
		return egress.Policy{}
	}
	return egress.Policy{Restricted: true, Allow: t.EgressAllow}.With(s.AgentEgress()...)
}

// sandboxEgress is the policy a sandbox gets when it starts: its environment's,
// or the one it had if the environment is gone.
func (s *Service) sandboxEgress(ctx context.Context, x *store.Sandbox) egress.Policy {
	if x.EnvironmentID != "" {
		if t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID); err == nil {
			return s.egressOf(t)
		}
	}
	return policyOf(x)
}

// applyEgress gives a stopped sandbox its environment's current policy.
func (s *Service) applyEgress(ctx context.Context, x *store.Sandbox) error {
	p := s.sandboxEgress(ctx, x)
	if p.Restricted == policyOf(x).Restricted && slices.Equal(p.Allow, policyOf(x).Allow) {
		return nil
	}
	if err := s.Runner.SetEgress(ctx, x.DriverRef, p); err != nil {
		return fmt.Errorf("egress profile: %w", err)
	}
	return s.recordEgress(ctx, x, p)
}

func (s *Service) recordEgress(ctx context.Context, x *store.Sandbox, p egress.Policy) error {
	b := ""
	if p.Restricted {
		j, _ := json.Marshal(p)
		b = string(j)
	}
	x.Egress = b
	return s.Store.SetSandboxEgress(ctx, x.ID, b)
}

// policyOf is the policy a sandbox last started with.
func policyOf(x *store.Sandbox) egress.Policy {
	var p egress.Policy
	if x.Egress != "" {
		if err := json.Unmarshal([]byte(x.Egress), &p); err != nil {
			return egress.Policy{Restricted: true}
		}
	}
	return p
}

// EgressDenied tells a sandbox's sessions that a host was blocked, so the
// person sees why a command failed. The runner calls it at most once per host
// every few minutes.
func (s *Service) EgressDenied(ref, host string) {
	ctx := context.Background()
	x, err := s.Store.SandboxByRef(ctx, ref)
	if err != nil {
		return
	}
	es, err := s.Store.ListSessions(ctx, x.ID)
	if err != nil {
		return
	}
	env := "its environment"
	if t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID); err == nil {
		env = t.Name
	}
	text := fmt.Sprintf("Blocked a connection to %s: it is not in the egress allowlist of %s. A maintainer can add it with Network on the Environments page.", host, env)
	for _, e := range es {
		s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: text, Level: "warn"})
	}
}
