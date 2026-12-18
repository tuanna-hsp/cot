package agentd

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tuanna-hsp/cot/internal/proto"
)

// cot's own MCP server lets the agent read its session's environment and
// propose changes to it. The harness runs it as `cot-agent mcp`, as the
// session's user; it calls back into this agent with a token of the session.
// That token only reads the environment and asks: cotd applies a change
// after the user approves it in the web UI, and only if they may edit it.

// ToolServerName is the name the agent knows cot's MCP server by.
const ToolServerName = "cot"

const maxProposal = 256 << 10

// toolServer returns cot's MCP server for a session.
func (m *Manager) toolServer(token string) proto.MCPServer {
	cmd := m.ToolCommand
	if len(cmd) == 0 {
		cmd = []string{"/usr/local/bin/cot-agent", "mcp"}
	}
	addr := m.ToolAddr
	if addr == "" {
		addr = "127.0.0.1:7701"
	}
	return proto.MCPServer{Name: ToolServerName, Type: "stdio", Command: cmd[0], Args: cmd[1:],
		Env: []proto.NameValue{{Name: "COT_AGENT_ADDR", Value: addr}, {Name: "COT_TOOL_TOKEN", Value: token}}}
}

// withTools gives a start request cot's MCP server, in place of any of the
// same name, if cotd sent the session's environment.
func (m *Manager) withTools(s *Session, req *proto.StartSessionReq) {
	if req.Environment == nil {
		return
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	s.env, s.toolToken = req.Environment, hex.EncodeToString(b)
	out := []proto.MCPServer{m.toolServer(s.toolToken)}
	for _, x := range req.MCPServers {
		if x.Name != ToolServerName {
			out = append(out, x)
		}
	}
	req.MCPServers = out
}

func (m *Manager) byToolToken(tok string) *Session {
	if tok == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		s.mu.Lock()
		ok := s.toolToken != "" && subtle.ConstantTimeCompare([]byte(s.toolToken), []byte(tok)) == 1
		s.mu.Unlock()
		if ok {
			return s
		}
	}
	return nil
}

// Environment returns the session's environment as it last heard of it.
func (s *Session) Environment() (*proto.EnvironmentInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.env == nil {
		return nil, errors.New("this session has no environment")
	}
	e := *s.env
	return &e, nil
}

// ProposeEnvironment asks the user to apply a change to the environment and
// waits for the answer, which it returns in words for the agent.
func (s *Session) ProposeEnvironment(ctx context.Context, c proto.EnvironmentChange) (string, error) {
	env, err := s.Environment()
	if err != nil {
		return "", err
	}
	if !env.Editable {
		return "", fmt.Errorf("the user may not change the environment %s: only its maintainers or an admin may. Tell the user what to change instead", env.Name)
	}
	if c.Empty() {
		return "", errors.New("give at least one of setup_script, startup_script, egress_mode and egress_allow")
	}
	if c.EgressMode != nil && *c.EgressMode != "open" && *c.EgressMode != "allowlist" {
		return "", errors.New(`egress_mode is "open" or "allowlist"`)
	}
	c.Environment = env.Name
	var what []string
	for _, x := range []struct {
		set  bool
		name string
	}{{c.SetupScript != nil, "setup script"}, {c.StartupScript != nil, "startup script"}, {c.EgressMode != nil || c.EgressAllow != nil, "network access"}} {
		if x.set {
			what = append(what, x.name)
		}
	}
	title := fmt.Sprintf("Change the %s of the environment %s", strings.Join(what, ", "), env.Name)
	ans := s.ask(ctx, proto.PermissionRequestedPayload{
		Tool: proto.ToolPayload{ToolCallID: "cot-environment-" + randomID(), Title: title, Kind: "other"},
		Options: []proto.PermissionOption{
			{OptionID: proto.OptionApply, Name: "Apply", Kind: "allow_once"},
			{OptionID: proto.OptionReject, Name: "Reject", Kind: "reject_once"},
		},
		Environment: &c,
	})
	switch ans.OptionID {
	case "":
		return "The request was cancelled: the user stopped the turn or it timed out. Nothing changed.", nil
	case proto.OptionApply:
		if ans.Message != "" {
			return ans.Message, nil
		}
		return "The user approved the change and it was applied.", nil
	}
	if ans.Message != "" {
		return ans.Message, nil
	}
	return "The user rejected the change. Nothing changed; ask them what they want instead.", nil
}

// toolRoutes serve cot's MCP server, `cot-agent mcp`, with a session's tool token.
func (s *Server) toolRoutes(mux *http.ServeMux) {
	session := func(h func(http.ResponseWriter, *http.Request, *Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			sess := s.Manager.byToolToken(tok)
			if sess == nil {
				writeErr(w, http.StatusUnauthorized, errors.New("missing or wrong tool token"))
				return
			}
			h(w, r, sess)
		}
	}
	mux.HandleFunc("GET /v1/tool/environment", session(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		env, err := sess.Environment()
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, 200, env)
	}))
	mux.HandleFunc("POST /v1/tool/environment", session(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		var c proto.EnvironmentChange
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxProposal)).Decode(&c); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		msg, err := sess.ProposeEnvironment(r.Context(), c)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, 200, map[string]string{"message": msg})
	}))
}
