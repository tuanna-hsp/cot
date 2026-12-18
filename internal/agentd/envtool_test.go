package agentd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp"
	"github.com/tuanna-hsp/cot/internal/proto"
)

// mcpClient runs cot's MCP server in-process, as the harness would.
func mcpClient(t *testing.T, addr, tok string) *acp.Conn {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = ServeMCP(inR, outW, addr, tok, "test"); outW.Close() }()
	t.Cleanup(func() { inW.Close() })
	c := acp.NewConn(outR, inW, nil)
	if err := c.Call(context.Background(), "initialize", map[string]any{"protocolVersion": "2025-06-18"}, nil); err != nil {
		t.Fatal(err)
	}
	return c
}

type toolRes struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func callTool(t *testing.T, c *acp.Conn, name string, args any) toolRes {
	t.Helper()
	var r toolRes
	if err := c.Call(context.Background(), "tools/call", map[string]any{"name": name, "arguments": args}, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Content) == 0 {
		t.Fatalf("%s: no content", name)
	}
	return r
}

func startWithEnv(t *testing.T, env *proto.EnvironmentInfo) (*Manager, *httptest.Server, client) {
	t.Helper()
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Manager: mgr, Token: token}).Handler())
	t.Cleanup(ts.Close)
	mgr.ToolAddr = strings.TrimPrefix(ts.URL, "http://")
	c := client{t, ts.URL}
	exe, _ := os.Executable()
	c.do("POST", "/v1/sessions", proto.StartSessionReq{
		ID: "s1", Harness: "echo", Command: []string{exe}, Cwd: t.TempDir(), UID: uint32(os.Getuid()),
		Env:         map[string]string{"COT_TEST_ECHO": "1"},
		MCPServers:  []proto.MCPServer{{Name: ToolServerName, Type: "stdio", Command: "fake"}, {Name: "other", Type: "stdio", Command: "x"}},
		Environment: env,
	}, 201)
	stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindSessionStarted })
	return mgr, ts, c
}

func TestToolServerReplacesOneOfTheSameName(t *testing.T) {
	m := &Manager{ToolAddr: "127.0.0.1:1"}
	s := &Session{}
	req := proto.StartSessionReq{MCPServers: []proto.MCPServer{{Name: ToolServerName, Command: "fake"}, {Name: "other"}}}
	m.withTools(s, &req)
	if len(req.MCPServers) != 2 || req.MCPServers[0].Command != "fake" || s.toolToken != "" {
		t.Fatalf("without an environment the servers must stay: %+v", req.MCPServers)
	}
	req.Environment = &proto.EnvironmentInfo{Name: "web"}
	m.withTools(s, &req)
	if len(req.MCPServers) != 2 || req.MCPServers[0].Command != "/usr/local/bin/cot-agent" || req.MCPServers[1].Name != "other" {
		t.Fatalf("servers: %+v", req.MCPServers)
	}
	if s.toolToken == "" || req.MCPServers[0].Env[1].Value != s.toolToken {
		t.Fatalf("the server must get the session's token: %+v", req.MCPServers[0].Env)
	}
}

func TestProposeEnvironmentChange(t *testing.T) {
	mgr, ts, c := startWithEnv(t, &proto.EnvironmentInfo{Name: "web", SetupScript: "apt-get install -y git", EgressMode: "open", Editable: true})
	sess, _ := mgr.Get("s1")
	addr := strings.TrimPrefix(ts.URL, "http://")

	// Other tokens, including the agent's own, get nothing.
	for _, tok := range []string{"", token, "wrong"} {
		req, _ := http.NewRequest("GET", ts.URL+"/v1/tool/environment", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q: %d", tok, res.StatusCode)
		}
	}

	mcp := mcpClient(t, addr, sess.toolToken)
	var list struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := mcp.Call(context.Background(), "tools/list", map[string]any{}, &list); err != nil || len(list.Tools) != 2 {
		t.Fatalf("tools: %+v %v", list, err)
	}
	if r := callTool(t, mcp, "get_environment", map[string]any{}); r.IsError || !strings.Contains(r.Content[0].Text, "apt-get install -y git") {
		t.Fatalf("get_environment: %+v", r)
	}
	if r := callTool(t, mcp, "propose_environment_change", map[string]any{"reason": "nothing"}); !r.IsError {
		t.Fatalf("an empty change must fail: %+v", r)
	}

	got := make(chan toolRes, 1)
	go func() {
		got <- callTool(t, mcp, "propose_environment_change", map[string]any{
			"setup_script": "apt-get install -y git golang", "egress_allow": []string{"proxy.golang.org"}, "reason": "build Go",
		})
	}()
	evs := stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindPermissionReq })
	var p proto.PermissionRequestedPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	ch := p.Environment
	if ch == nil || ch.Environment != "web" || ch.SetupScript == nil || *ch.SetupScript != "apt-get install -y git golang" ||
		ch.StartupScript != nil || ch.EgressAllow == nil || (*ch.EgressAllow)[0] != "proxy.golang.org" || ch.Reason != "build Go" {
		t.Fatalf("request: %+v", ch)
	}
	if len(p.Options) != 2 || p.Options[0].OptionID != proto.OptionApply {
		t.Fatalf("options: %+v", p.Options)
	}
	c.do("POST", "/v1/sessions/s1/permission", proto.PermissionReq{RequestID: p.RequestID, OptionID: proto.OptionApply,
		Message: "applied it", Environment: &proto.EnvironmentInfo{Name: "web", SetupScript: "apt-get install -y git golang", Editable: true}}, 204)
	select {
	case r := <-got:
		if r.IsError || r.Content[0].Text != "applied it" {
			t.Fatalf("answer: %+v", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the tool did not return")
	}
	if r := callTool(t, mcp, "get_environment", map[string]any{}); !strings.Contains(r.Content[0].Text, "golang") {
		t.Fatalf("the agent must see the environment as it is now: %s", r.Content[0].Text)
	}
	if st := sess.Info().State; st != StateIdle {
		t.Fatalf("a request outside a turn must leave the session idle, not %s", st)
	}

	// A rejection says so.
	go func() {
		got <- callTool(t, mcp, "propose_environment_change", map[string]any{"startup_script": "make", "reason": "r"})
	}()
	evs = stream(t, ts.URL, "s1", evs[len(evs)-1].Seq, func(e proto.Event) bool { return e.Kind == proto.KindPermissionReq })
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &p)
	c.do("POST", "/v1/sessions/s1/permission", proto.PermissionReq{RequestID: p.RequestID, OptionID: proto.OptionReject}, 204)
	if r := <-got; !strings.Contains(r.Content[0].Text, "rejected") {
		t.Fatalf("rejection: %+v", r)
	}
}

func TestProposalNeedsTheRightToEdit(t *testing.T) {
	mgr, ts, _ := startWithEnv(t, &proto.EnvironmentInfo{Name: "web", Editable: false})
	sess, _ := mgr.Get("s1")
	mcp := mcpClient(t, strings.TrimPrefix(ts.URL, "http://"), sess.toolToken)
	r := callTool(t, mcp, "propose_environment_change", map[string]any{"startup_script": "make", "reason": "r"})
	if !r.IsError || !strings.Contains(r.Content[0].Text, "maintainers") {
		t.Fatalf("result: %+v", r)
	}
}
