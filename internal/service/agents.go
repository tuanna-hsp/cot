package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// checkAgents returns the agents to install: want without duplicates, or all
// that Cot can install if want is nil.
func (s *Service) checkAgents(want []string) ([]string, error) {
	all := []string{}
	for _, h := range s.Harnesses.List() {
		if h.Installable() {
			all = append(all, h.ID)
		}
	}
	if want == nil {
		return all, nil
	}
	out := []string{}
	for _, id := range want {
		if !slices.Contains(all, id) {
			return nil, invalid("Cot cannot install the agent %q. Choose from: %s", id, strings.Join(all, ", "))
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// installAgents installs the current versions of agents that checkAgents let
// through.
func (s *Service) installAgents(ctx context.Context, t *store.Environment, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	res, err := s.Runner.Exec(ctx, t.DriverRef, runner.ExecReq{Command: append([]string{"bash", "-s", "--"}, ids...), Stdin: harness.InstallScript, Cwd: "/root"})
	if err != nil {
		return fmt.Errorf("install the agents: %w", err)
	}
	if res.Exit != 0 {
		out := strings.TrimSpace(res.Stderr)
		return invalid("installing the agents failed: %s", out[max(0, len(out)-600):])
	}
	return nil
}

// findAgents lists the agents in a running environment, however they got
// there. It looks where cot-agent does.
func (s *Service) findAgents(ctx context.Context, t *store.Environment) ([]string, error) {
	var script strings.Builder
	script.WriteString(`PATH="$HOME/.local/bin:$PATH"` + "\n")
	for _, h := range s.Harnesses.List() {
		if h.Installable() {
			fmt.Fprintf(&script, "command -v %s >/dev/null && echo 'agent %s'\n", h.ACPCommand[0], h.ID)
		}
	}
	script.WriteString("echo checked\n")
	res, err := s.execAsDev(ctx, &store.Sandbox{DriverRef: t.DriverRef}, script.String())
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if lines[len(lines)-1] != "checked" {
		return nil, fmt.Errorf("look for agents: exit %d: %s", res.Exit, res.Stderr)
	}
	out := []string{}
	for _, l := range lines {
		if id, ok := strings.CutPrefix(l, "agent "); ok {
			out = append(out, id)
		}
	}
	return out, nil
}

// snapshotAgents is what a new snapshot records; nil if it is not known.
func (s *Service) snapshotAgents(ctx context.Context, t *store.Environment) json.RawMessage {
	ids, err := s.findAgents(ctx, t)
	if err != nil {
		s.Log.Warn("list environment agents", "environment", t.Name, "err", err)
		return nil
	}
	b, _ := json.Marshal(ids)
	return b
}

// checkInstalled refuses an agent that the snapshot is known to lack. Any
// other problem with the snapshot is left to CreateSandbox.
func (s *Service) checkInstalled(ctx context.Context, environment, label string, h harness.Harness) error {
	if !h.Installable() {
		return nil
	}
	t, err := s.Store.GetEnvironmentByName(ctx, environment)
	if err != nil {
		return nil
	}
	sn, err := s.Store.GetSnapshot(ctx, t.ID, label)
	if err != nil || len(sn.Agents) == 0 {
		return nil
	}
	var ids []string
	if json.Unmarshal(sn.Agents, &ids) != nil || slices.Contains(ids, h.ID) {
		return nil
	}
	return invalid("%s is not in the snapshot %s@%s. Add it with Agents in Settings → Environments, then take a new snapshot", h.DisplayName, t.Name, sn.Label)
}

// EnvironmentAgents lists the agents in an environment, for its maintainers.
func (s *Service) EnvironmentAgents(ctx context.Context, actor *store.User, name string) ([]string, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	release, err := s.useEnvironment(ctx, t)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.findAgents(ctx, t)
}

// InstallAgentsReq picks agents; nil means those that are installed already.
type InstallAgentsReq struct {
	Agents []string `json:"agents"`
}

// InstallAgents installs the current versions of agents in an environment.
// Sessions get them with its next snapshot. It takes the edit lock.
func (s *Service) InstallAgents(ctx context.Context, actor *store.User, name string, req InstallAgentsReq) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	ids, err := s.checkAgents(req.Agents)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireLock(ctx, actor, t); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Minute)
	defer cancel()
	release, err := s.useEnvironment(ctx, t)
	if err != nil {
		return nil, err
	}
	defer release()
	if req.Agents == nil {
		if ids, err = s.findAgents(ctx, t); err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return nil, invalid("choose at least one agent to install")
	}
	s.Audit.Record(ctx, actor.ID, "environment.agents", "environment", name, map[string]any{"agents": ids})
	if err := s.installAgents(ctx, t, ids); err != nil {
		return nil, err
	}
	return s.Store.GetEnvironment(ctx, t.ID)
}
