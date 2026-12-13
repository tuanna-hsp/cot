package service

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// MCP servers give agents more tools, such as an issue tracker's. Like skills,
// global ones are for everyone and only admins change them, and each user's
// own replace a global one of the same name. Agents get them when a session's
// agent starts: a program that the agent runs in the sandbox, or a URL.
//
// Secret values are never stored here. An env or header value names a secret
// or a credential as ${NAME}, filled in inside the sandbox from the user's
// own, so one shared server can use each user's token.

const (
	maxMCPServers = 50 // per scope
	maxMCPPairs   = 32
	maxMCPValue   = 8 << 10
)

var (
	mcpName    = regexp.MustCompile(`^[a-z0-9]+([-_][a-z0-9]+)*$`)
	envName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	headerName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	// Names whose values are secrets, so they must be ${NAME} references.
	secretEnvName    = regexp.MustCompile(`(?i)(^|_)(TOKEN|SECRET|PASSWORD|PASSWD|API_?KEY|ACCESS_KEY|PRIVATE_KEY|PAT)$`)
	secretHeaderName = regexp.MustCompile(`(?i)^(authorization|proxy-authorization|cookie|x-api-key|api-key|.*token.*|.*secret.*)$`)
)

// MCPReq names an MCP server, and how to reach it when setting one.
type MCPReq struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
	store.MCPSpec
}

// ListMCPServers lists the global MCP servers and the actor's own.
func (s *Service) ListMCPServers(ctx context.Context, actor *store.User) ([]*store.MCPServer, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListMCPServers(ctx, actor.ID)
}

func mcpScope(actor *store.User, scope string) (string, error) {
	switch scope {
	case store.SkillGlobal:
		return "", authz.Can(actor, authz.MCPShared, authz.Resource{})
	case store.SkillPersonal:
		return skillScope(actor, scope)
	}
	return "", invalid("an MCP server is %s or %s", store.SkillGlobal, store.SkillPersonal)
}

// SetMCPServer adds or replaces an MCP server. Sessions get it when their
// agent next starts.
func (s *Service) SetMCPServer(ctx context.Context, actor *store.User, req MCPReq) (*store.MCPServer, error) {
	owner, err := mcpScope(actor, req.Scope)
	if err != nil {
		return nil, err
	}
	spec, err := checkMCP(req.Name, req.MCPSpec)
	if err != nil {
		return nil, err
	}
	all, err := s.Store.ListMCPServers(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, o := range all {
		if o.Scope == req.Scope && o.Name != req.Name {
			n++
		}
	}
	if n >= maxMCPServers {
		return nil, invalid("there are already %d MCP servers here; delete one first", maxMCPServers)
	}
	x := &store.MCPServer{Scope: req.Scope, OwnerID: owner, Name: req.Name, MCPSpec: spec, UpdatedBy: actor.ID}
	if err := s.Store.PutMCPServer(ctx, x); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "mcp.set", "mcp_server", req.Scope+"/"+req.Name, map[string]any{"type": spec.Type})
	return x, nil
}

// DeleteMCPServer removes an MCP server.
func (s *Service) DeleteMCPServer(ctx context.Context, actor *store.User, req MCPReq) error {
	owner, err := mcpScope(actor, req.Scope)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteMCPServer(ctx, req.Scope, owner, req.Name); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "mcp.delete", "mcp_server", req.Scope+"/"+req.Name, nil)
	return nil
}

func text(v string, max int) bool {
	if len(v) > max {
		return false
	}
	for _, r := range v {
		if r == unicode.ReplacementChar || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// checkMCP checks a spec and returns it with only the fields of its type.
func checkMCP(name string, in store.MCPSpec) (store.MCPSpec, error) {
	if len(name) > 64 || !mcpName.MatchString(name) {
		return in, invalid("a name has lowercase letters, digits and single hyphens or underscores, up to 64 characters, such as linear")
	}
	pairs := func(what string, kv []store.NameValue, valid *regexp.Regexp, secret *regexp.Regexp) ([]store.NameValue, error) {
		if len(kv) > maxMCPPairs {
			return nil, invalid("an MCP server has at most %d %s", maxMCPPairs, what)
		}
		seen := map[string]bool{}
		out := []store.NameValue{}
		for _, x := range kv {
			x.Name = strings.TrimSpace(x.Name)
			switch {
			case !valid.MatchString(x.Name) || len(x.Name) > 128:
				return nil, invalid("%q cannot be the name of one of the %s", x.Name, what)
			case seen[strings.ToLower(x.Name)]:
				return nil, invalid("%s is set twice", x.Name)
			case !text(x.Value, maxMCPValue):
				return nil, invalid("the value of %s must be one line of up to %d KB", x.Name, maxMCPValue>>10)
			case secret.MatchString(x.Name) && x.Value != "" && !secretRef.MatchString(x.Value):
				return nil, invalid("the value of %s looks like a secret. Save it in Settings → Secrets, then write ${ITS_NAME} here, such as Bearer ${GH_TOKEN}", x.Name)
			}
			seen[strings.ToLower(x.Name)] = true
			out = append(out, x)
		}
		return out, nil
	}
	var out store.MCPSpec
	var err error
	switch in.Type {
	case "stdio":
		out = store.MCPSpec{Type: in.Type, Command: strings.TrimSpace(in.Command), Args: []string{}}
		if out.Command == "" || !text(out.Command, 1024) {
			return out, invalid("give the command that starts the server, such as npx")
		}
		if len(in.Args) > 64 {
			return out, invalid("a command has at most 64 arguments")
		}
		for _, a := range append([]string{out.Command}, in.Args...) {
			if !text(a, 4096) {
				return out, invalid("an argument must be one line of up to 4 KB")
			}
			if secretRef.MatchString(a) {
				return out, invalid("secrets cannot go on the command line, where other programs can read them; pass them in an environment variable")
			}
		}
		out.Args = append(out.Args, in.Args...)
		if out.Env, err = pairs("environment variables", in.Env, envName, secretEnvName); err != nil {
			return out, err
		}
	case "http":
		out = store.MCPSpec{Type: in.Type, URL: strings.TrimSpace(in.URL)}
		u, perr := url.Parse(out.URL)
		if perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || !text(out.URL, 2048) {
			return out, invalid("give the server's URL, such as https://mcp.linear.app/mcp")
		}
		if u.User != nil || strings.Contains(out.URL, "${") {
			return out, invalid("secrets cannot go in the URL; pass them in a header such as Authorization: Bearer ${TOKEN}")
		}
		if out.Headers, err = pairs("headers", in.Headers, headerName, secretHeaderName); err != nil {
			return out, err
		}
	default:
		return out, invalid("an MCP server is a command (stdio) or a URL (http)")
	}
	return out, nil
}

// secretRef matches ${NAME}, as cot-agent fills it in.
var secretRef = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// sessionMCP is what a user's sessions get: the global MCP servers, with their
// own in place of any of the same name.
func (s *Service) sessionMCP(ctx context.Context, userID string) []proto.MCPServer {
	all, err := s.Store.ListMCPServers(ctx, userID)
	if err != nil {
		s.Log.Warn("list MCP servers", "user", userID, "err", err)
		return nil
	}
	at := map[string]int{}
	var out []proto.MCPServer
	for _, x := range all {
		kv := func(in []store.NameValue) []proto.NameValue {
			var o []proto.NameValue
			for _, p := range in {
				o = append(o, proto.NameValue{Name: p.Name, Value: p.Value})
			}
			return o
		}
		m := proto.MCPServer{Name: x.Name, Type: x.Type, Command: x.Command, Args: x.Args, Env: kv(x.Env), URL: x.URL, Headers: kv(x.Headers)}
		if i, ok := at[x.Name]; ok {
			if x.Scope == store.SkillPersonal {
				out[i] = m
			}
			continue
		}
		at[x.Name] = len(out)
		out = append(out, m)
	}
	return out
}
