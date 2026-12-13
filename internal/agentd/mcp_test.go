package agentd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/proto"
)

func TestMCPServers(t *testing.T) {
	in := []proto.MCPServer{
		{Name: "files", Type: "stdio", Command: "npx", Args: []string{"-y", "server"}, Env: []proto.NameValue{{Name: "TOKEN", Value: "${GH_TOKEN}"}, {Name: "MODE", Value: "ro"}}},
		{Name: "linear", Type: "http", URL: "https://mcp.linear.app/mcp", Headers: []proto.NameValue{{Name: "Authorization", Value: "Bearer ${LINEAR_KEY}"}}},
		{Name: "jira", Type: "http", URL: "https://x/mcp", Headers: []proto.NameValue{{Name: "Authorization", Value: "Bearer ${JIRA_TOKEN}"}}},
		{Name: "bare", Type: "stdio", Command: "srv"},
	}
	secrets := map[string]string{"GH_TOKEN": "ghp_1", "LINEAR_KEY": "lin_2"}
	out, skipped := mcpServers(in, secrets, true)
	b, _ := json.Marshal(out)
	want := `[{"args":["-y","server"],"command":"npx","env":[{"name":"TOKEN","value":"ghp_1"},{"name":"MODE","value":"ro"}],"name":"files"},` +
		`{"headers":[{"name":"Authorization","value":"Bearer lin_2"}],"name":"linear","type":"http","url":"https://mcp.linear.app/mcp"},` +
		`{"args":[],"command":"srv","env":[],"name":"bare"}]`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "jira") || !strings.Contains(skipped[0], "JIRA_TOKEN") {
		t.Fatalf("skipped %v", skipped)
	}

	// An agent without HTTP support gets the programs only.
	out, skipped = mcpServers(in[:2], secrets, false)
	if len(out) != 1 || len(skipped) != 1 || !strings.Contains(skipped[0], "linear") {
		t.Fatalf("%v %v", out, skipped)
	}
	// No servers is an empty list, which ACP requires.
	if out, _ := mcpServers(nil, nil, true); out == nil {
		t.Fatal("nil list")
	}
}
