package service

import (
	"context"
	"errors"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestMCPServers(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	stdio := func(cmd string, args []string, env ...store.NameValue) store.MCPSpec {
		return store.MCPSpec{Type: "stdio", Command: cmd, Args: args, Env: env}
	}
	web := func(u string, h ...store.NameValue) store.MCPSpec {
		return store.MCPSpec{Type: "http", URL: u, Headers: h}
	}
	kv := func(n, v string) store.NameValue { return store.NameValue{Name: n, Value: v} }
	set := func(u *store.User, scope, name string, spec store.MCPSpec) error {
		_, err := e.svc.SetMCPServer(ctx, u, MCPReq{Scope: scope, Name: name, MCPSpec: spec})
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(set(e.admin, "global", "github", web("https://api.githubcopilot.com/mcp/", kv("Authorization", "Bearer ${GH_TOKEN}"))))
	must(set(e.admin, "global", "files", stdio("npx", []string{"-y", "@modelcontextprotocol/server-filesystem", "/work"}, kv("MAX_TOKENS", "1000"))))
	must(set(e.alice, "personal", "files", stdio("my-files", nil)))
	must(set(e.bob, "personal", "notes", web("http://notes.example/mcp")))

	if err := set(e.alice, "global", "x", stdio("x", nil)); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member sets a global one: %v", err)
	}
	if err := e.svc.DeleteMCPServer(ctx, e.alice, MCPReq{Scope: "global", Name: "github"}); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("member deletes a global one: %v", err)
	}
	for what, spec := range map[string]store.MCPSpec{
		"no type":             {Command: "x"},
		"no command":          stdio(" ", nil),
		"secret in args":      stdio("x", []string{"--token=${GH_TOKEN}"}),
		"newline in args":     stdio("x", []string{"a\nb"}),
		"literal token env":   stdio("x", nil, kv("GITHUB_TOKEN", "ghp_123")),
		"literal api key":     stdio("x", nil, kv("OPENAI_API_KEY", "sk-1")),
		"bad env name":        stdio("x", nil, kv("1A", "v")),
		"env twice":           stdio("x", nil, kv("A", "1"), kv("A", "2")),
		"not a URL":           web("mcp.example"),
		"ftp":                 web("ftp://x/mcp"),
		"secret in URL":       web("https://x/mcp?key=${K}"),
		"password in URL":     web("https://u:p@x/mcp"),
		"literal auth header": web("https://x/mcp", kv("Authorization", "Bearer abc")),
		"header with newline": web("https://x/mcp", kv("X-Team", "a\r\nb")),
		"bad header name":     web("https://x/mcp", kv("X Team", "a")),
	} {
		if err := set(e.alice, "personal", "x", spec); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, n := range []string{"", "GitHub", "a b", "-a", "a__b", "../x"} {
		if err := set(e.alice, "personal", n, stdio("x", nil)); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", n, err)
		}
	}
	// Fields of the other type are dropped.
	must(set(e.alice, "personal", "mixed", store.MCPSpec{Type: "http", URL: "https://x/mcp", Command: "x", Env: []store.NameValue{kv("A", "1")}}))

	got := e.svc.sessionMCP(ctx, e.alice.ID)
	if len(got) != 3 || got[0].Name != "files" || got[0].Command != "my-files" || got[1].Name != "github" || got[2].Name != "mixed" || got[2].Command != "" || got[2].Env != nil {
		t.Fatalf("alice gets %+v", got)
	}
	if got[1].Headers[0].Value != "Bearer ${GH_TOKEN}" {
		t.Fatalf("the reference was not kept for the sandbox: %+v", got[1])
	}
	list, err := e.svc.ListMCPServers(ctx, e.alice)
	must(err)
	for _, x := range list {
		if x.Name == "notes" {
			t.Fatal("alice sees bob's server")
		}
	}
	if err := e.svc.DeleteMCPServer(ctx, e.bob, MCPReq{Scope: "personal", Name: "files"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob deleted alice's: %v", err)
	}
	must(e.svc.DeleteMCPServer(ctx, e.alice, MCPReq{Scope: "personal", Name: "files"}))
	if got := e.svc.sessionMCP(ctx, e.alice.ID); got[0].Command != "npx" {
		t.Fatalf("the shared one did not come back: %+v", got[0])
	}
}
