package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tuanna-hsp/cot/internal/acp"
	"github.com/tuanna-hsp/cot/internal/proto"
)

const mcpInstructions = `Cot runs this session in a sandbox made from an environment. Its setup script runs as root on a fresh Debian image when a session first needs the environment, and its result is cached. Its startup script runs at the start of every session. Its network access is open or limited to an allowlist of hosts. To install tools or let the sandbox reach a host for good, read the environment with get_environment and propose a change with propose_environment_change: the user approves it in Cot.`

var mcpTools = []map[string]any{
	{
		"name":        "get_environment",
		"description": "Read the environment of this session: its setup script, startup script and network access, and whether the user may change it.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name": "propose_environment_change",
		"description": "Ask the user to change the environment of this session. Read it with get_environment first. " +
			"Give only the fields to change, each in full: a script replaces the current one, egress_allow replaces the allowlist. " +
			"The user sees the change and applies or rejects it in Cot; this call waits for the answer. " +
			"A new setup script takes effect in sessions started after the change, the startup script when a session starts, network access when its sandbox starts. " +
			"Keep secrets out of scripts: builds that leave credentials behind are refused.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"setup_script":   map[string]any{"type": "string", "description": "The whole new setup script: bash, run as root on Debian 13 when the environment is built."},
				"startup_script": map[string]any{"type": "string", "description": "The whole new startup script, run at the start of every session."},
				"egress_mode":    map[string]any{"type": "string", "enum": []string{"open", "allowlist"}, "description": "open reaches any host; allowlist only the hosts in egress_allow and those always allowed."},
				"egress_allow":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The whole new allowlist: host names such as github.com, or *.example.com for its subdomains."},
				"reason":         map[string]any{"type": "string", "description": "Why the change is needed, in a sentence the user reads before approving."},
			},
			"required": []string{"reason"},
		},
	},
}

// ServeMCP serves cot's MCP server on r and w (`cot-agent mcp`). It asks the
// agent at addr, as the session that token belongs to.
func ServeMCP(r io.Reader, w io.Writer, addr, token, version string) error {
	t := &toolClient{base: "http://" + addr, token: token}
	conn := acp.NewConn(r, w, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(params, &p)
			if p.ProtocolVersion == "" {
				p.ProtocolVersion = "2025-06-18"
			}
			return map[string]any{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]string{"name": ToolServerName, "version": version},
				"instructions":    mcpInstructions,
			}, nil
		case "ping":
			return map[string]any{}, nil
		case "tools/list":
			return map[string]any{"tools": mcpTools}, nil
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: err.Error()}
			}
			text, err := t.call(ctx, p.Name, p.Arguments)
			if err != nil {
				return toolResult(err.Error(), true), nil
			}
			return toolResult(text, false), nil
		}
		if strings.HasPrefix(method, "notifications/") {
			return nil, nil
		}
		return nil, &acp.Error{Code: acp.CodeMethodNotFound, Message: "method not found: " + method}
	})
	<-conn.Done()
	return conn.Err()
}

func toolResult(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isErr}
}

type toolClient struct {
	base, token string
}

func (t *toolClient) call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	switch name {
	case "get_environment":
		var env proto.EnvironmentInfo
		if err := t.do(ctx, "GET", nil, &env); err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(env, "", "  ")
		return string(b), nil
	case "propose_environment_change":
		var c proto.EnvironmentChange
		if len(args) > 0 {
			if err := json.Unmarshal(args, &c); err != nil {
				return "", fmt.Errorf("invalid arguments: %v", err)
			}
		}
		c.Environment = ""
		if strings.TrimSpace(c.Reason) == "" {
			return "", errors.New("give the reason for the change")
		}
		var res struct {
			Message string `json:"message"`
		}
		if err := t.do(ctx, "POST", c, &res); err != nil {
			return "", err
		}
		return res.Message, nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func (t *toolClient) do(ctx context.Context, method string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base+"/v1/tool/environment", rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach cot-agent: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return errors.New(e.Error)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
