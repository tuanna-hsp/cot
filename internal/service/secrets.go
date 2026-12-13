package service

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Secrets are environment variables for sessions (FR-4.3): shared ones, for
// everyone or for one environment, and the user's own, which win. They reach the
// agent, the startup script and terminals in memory, never an environment.

const (
	maxSecret  = 32 << 10
	maxSecrets = 100 // per scope
)

var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Variables that Cot or the shell sets.
var reservedNames = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "PWD", "TERM", "IFS", "ENV", "BASH_ENV", "SHELLOPTS", "BASHOPTS", "PS4", "PROMPT_COMMAND"}

// SecretReq names a secret, and its new value when setting one.
type SecretReq struct {
	Scope       string `json:"scope"`
	Environment string `json:"environment,omitempty"`
	Name        string `json:"name"`
	Value       string `json:"value"`
	// Hosts make it a network secret (see store.Secret.Hosts).
	Hosts []string `json:"hosts,omitempty"`
}

// ListSecrets lists the shared secrets and the actor's own, without values.
func (s *Service) ListSecrets(ctx context.Context, actor *store.User) ([]*store.Secret, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListSecrets(ctx, actor.ID)
}

// secretScope checks that the actor may change secrets there, and returns the
// scope's id.
func (s *Service) secretScope(ctx context.Context, actor *store.User, req SecretReq) (string, error) {
	switch req.Scope {
	case store.SecretPersonal:
		if actor == nil {
			return "", authz.Can(nil, authz.CredentialsManage, authz.Resource{})
		}
		return actor.ID, authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID})
	case store.SecretTeam:
		return "", authz.Can(actor, authz.SecretsShared, authz.Resource{})
	case store.SecretEnvironment:
		// Its maintainers manage them, as they do its startup script, which
		// runs in the same sessions.
		t, err := s.Store.GetEnvironmentByName(ctx, req.Environment)
		if err != nil {
			return "", err
		}
		return t.ID, authz.Can(actor, authz.EnvironmentEdit, s.environmentRes(t))
	}
	return "", invalid("a secret is for %s, %s or %s", store.SecretTeam, store.SecretEnvironment, store.SecretPersonal)
}

// SetSecret adds or replaces a secret.
func (s *Service) SetSecret(ctx context.Context, actor *store.User, req SecretReq) (*store.Secret, error) {
	id, err := s.secretScope(ctx, actor, req)
	if err != nil {
		return nil, err
	}
	if !secretName.MatchString(req.Name) {
		return nil, invalid("a name has letters, digits and _, and does not start with a digit, such as DATABASE_URL")
	}
	up := strings.ToUpper(req.Name)
	for _, h := range s.Harnesses.List() {
		if up == h.TokenEnv {
			return nil, invalid("%s is set by Cot; add your %s token in Settings → Credentials instead", req.Name, h.DisplayName)
		}
		if up == h.ConfigDirEnv {
			return nil, invalid("%s is set by Cot; choose another name", req.Name)
		}
	}
	if slices.Contains(reservedNames, up) || strings.HasPrefix(up, "COT_") || strings.HasPrefix(up, "GIT_") || strings.HasPrefix(up, "LD_") {
		return nil, invalid("%s is set by the system; choose another name", req.Name)
	}
	if req.Value == "" || len(req.Value) > maxSecret || strings.ContainsRune(req.Value, 0) || !utf8.ValidString(req.Value) {
		return nil, invalid("the value must be text of 1 character to %d KB", maxSecret>>10)
	}
	hosts, err := egress.Normalize(req.Hosts)
	if err != nil {
		return nil, invalid("%v", err)
	}
	all, err := s.Store.ListSecrets(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, x := range all {
		if x.Scope == req.Scope && x.ScopeID == id && x.Name != req.Name {
			n++
		}
	}
	if n >= maxSecrets {
		return nil, invalid("there are already %d secrets here; delete one first", maxSecrets)
	}
	x := &store.Secret{Scope: req.Scope, ScopeID: id, Name: req.Name, UpdatedBy: actor.ID, Hosts: hosts}
	if req.Scope == store.SecretEnvironment {
		x.Environment = req.Environment
	}
	if x.Sealed, err = s.Secrets.Seal(sealLabel(x), req.Value); err != nil {
		if errors.Is(err, seal.ErrNoKey) {
			return nil, invalid("%v; the log of cotd says how to fix it", err)
		}
		return nil, err
	}
	if err := s.Store.PutSecret(ctx, x); err != nil {
		return nil, err
	}
	s.secretChanged(ctx, actor, "secret.set", x)
	return x, nil
}

// DeleteSecret removes a secret.
func (s *Service) DeleteSecret(ctx context.Context, actor *store.User, req SecretReq) error {
	id, err := s.secretScope(ctx, actor, req)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteSecret(ctx, req.Scope, id, req.Name); err != nil {
		return err
	}
	s.secretChanged(ctx, actor, "secret.delete", &store.Secret{Scope: req.Scope, ScopeID: id, Environment: req.Environment, Name: req.Name})
	return nil
}

// secretChanged records the change and restarts idle agents that should see
// it. Busy ones get it when they next start.
func (s *Service) secretChanged(ctx context.Context, actor *store.User, action string, x *store.Secret) {
	s.Audit.Record(ctx, actor.ID, action, "secret", x.Name, map[string]any{"scope": x.Scope, "environment": x.Environment, "hosts": x.Hosts})
	owners := []*store.User{actor}
	if x.Scope != store.SecretPersonal {
		us, err := s.Store.ListUsers(ctx)
		if err != nil {
			s.Log.Warn("restart agents after a secret change", "err", err)
			return
		}
		owners = us
	}
	for _, u := range owners {
		s.reloadAgentsIf(ctx, u, func(_ *store.Session, sbx *store.Sandbox) bool {
			return x.Scope != store.SecretEnvironment || sbx.EnvironmentID == x.ScopeID
		})
	}
}

func sealLabel(x *store.Secret) string { return x.Scope + "\x00" + x.ScopeID + "\x00" + x.Name }

// secretEnv returns the secrets for an owner's sandbox, and the names of those
// that could not be read.
func (s *Service) secretEnv(ctx context.Context, ownerID, environmentID string) (map[string]string, []string) {
	env, _, bad := s.secretVars(ctx, ownerID, environmentID)
	return env, bad
}

// secretVars is secretEnv, with the hosts of the network secrets among them.
func (s *Service) secretVars(ctx context.Context, ownerID, environmentID string) (map[string]string, map[string][]string, []string) {
	env := map[string]string{}
	hosts := map[string][]string{}
	all, err := s.Store.ListSecrets(ctx, ownerID)
	if err != nil {
		s.Log.Warn("list secrets", "user", ownerID, "err", err)
		return env, hosts, []string{"all"}
	}
	var bad []string
	for _, x := range all {
		if x.Scope == store.SecretEnvironment && x.ScopeID != environmentID {
			continue
		}
		v, err := s.Secrets.Open(sealLabel(x), x.Sealed)
		if err != nil {
			s.Log.Warn("read secret", "name", x.Name, "scope", x.Scope, "err", err)
			bad = append(bad, x.Name)
			continue
		}
		// Later ones win: personal over environment over team.
		env[x.Name] = v
		delete(hosts, x.Name)
		if len(x.Hosts) > 0 {
			hosts[x.Name] = x.Hosts
		}
	}
	return env, hosts, bad
}

// redact removes the secret values of env from a program's output.
func (s *Service) redact(env map[string]string, text string) string {
	var old []string
	for k, v := range env {
		if len(v) >= 6 && !strings.HasPrefix(k, "GIT_") && !slices.ContainsFunc(s.Harnesses.List(), func(h harness.Harness) bool { return h.ConfigDirEnv == k }) {
			old = append(old, v)
		}
	}
	// Longest first: one value may contain another.
	slices.SortFunc(old, func(a, b string) int { return len(b) - len(a) })
	for _, v := range old {
		text = strings.ReplaceAll(text, v, "•••")
	}
	return text
}
