// Package echo is a tiny ACP agent used to test Cot end to end without an
// AI subscription. Each prompt produces a short thought, a plan, a file-edit
// tool call that asks for permission (skipped in "yolo" mode), a diff, an
// optional shell command (prompts containing "run"), and a streamed reply.
//
// Run it with `cot-agent acp-echo`; it speaks ACP on stdin/stdout.
package echo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp"
)

type session struct {
	cwd    string
	mode   string
	turn   int
	model  string
	effort string
	used   int
	cancel context.CancelFunc
}

type agent struct {
	conn     *acp.Conn
	mu       sync.Mutex
	sessions map[string]*session
	prompts  int // across sessions, for the pretend plan limit
	// Delay between streamed chunks.
	Delay time.Duration
}

// Serve runs the echo agent until in closes.
func Serve(in io.Reader, out io.Writer, delay time.Duration) error {
	a := &agent{sessions: map[string]*session{}, Delay: delay}
	ready := make(chan struct{}) // a request may arrive before a.conn is set
	a.conn = acp.NewConn(in, out, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		<-ready
		return a.handle(ctx, method, params)
	})
	close(ready)
	return a.conn.Err()
}

var modes = map[string]any{
	"currentModeId": "ask",
	"availableModes": []map[string]string{
		{"id": "ask", "name": "Ask before edits", "description": "Request permission for file edits and commands"},
		{"id": "yolo", "name": "Autonomous", "description": "Never ask"},
	},
}

func (a *agent) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion":   acp.ProtocolVersion,
			"agentCapabilities": map[string]any{"loadSession": false, "promptCapabilities": map[string]bool{"image": true}, "sessionCapabilities": map[string]any{"additionalDirectories": map[string]any{}}, "quota": map[string]any{}, "mcpCapabilities": map[string]bool{"http": true}},
			"agentInfo":         map[string]string{"name": "cot-echo", "version": "1"},
			"authMethods":       []any{},
		}, nil
	case "quota/status":
		return a.quota(), nil
	case "session/new":
		var p struct {
			Cwd        string            `json:"cwd"`
			MCPServers []json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(params, &p)
		recordMCP(p.MCPServers)
		id := fmt.Sprintf("echo-%d", time.Now().UnixNano())
		a.mu.Lock()
		s := &session{cwd: p.Cwd, mode: "ask", model: "small", effort: "low"}
		a.sessions[id] = s
		a.mu.Unlock()
		go a.update(id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]string{
			{"name": "compact", "description": "Summarize the conversation to free context"},
		}})
		return map[string]any{"sessionId": id, "modes": modes, "configOptions": s.config()}, nil
	case "session/set_config_option":
		var p struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     string `json:"value"`
		}
		_ = json.Unmarshal(params, &p)
		s := a.get(p.SessionID)
		if s == nil {
			return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		switch {
		case p.ConfigID == "model" && (p.Value == "small" || p.Value == "large"):
			s.model = p.Value
		case p.ConfigID == "effort" && (p.Value == "low" || p.Value == "high"):
			s.effort = p.Value
		default:
			return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: "unknown option or value"}
		}
		return map[string]any{"configOptions": s.config()}, nil
	case "session/set_mode":
		var p struct {
			SessionID string `json:"sessionId"`
			ModeID    string `json:"modeId"`
		}
		_ = json.Unmarshal(params, &p)
		s := a.get(p.SessionID)
		if s == nil {
			return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		a.mu.Lock()
		s.mode = p.ModeID
		a.mu.Unlock()
		a.update(p.SessionID, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": p.ModeID})
		return map[string]any{}, nil
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		if s := a.get(p.SessionID); s != nil {
			a.mu.Lock()
			if s.cancel != nil {
				s.cancel()
			}
			a.mu.Unlock()
		}
		return nil, nil
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		s := a.get(p.SessionID)
		if s == nil {
			return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		var text []string
		images := 0
		for _, b := range p.Prompt {
			switch b.Type {
			case "text":
				text = append(text, b.Text)
			case "image":
				images++
			}
		}
		if images > 0 {
			text = append(text, fmt.Sprintf("(with %d images)", images))
		}
		// For tests of what follows a used-up plan: fail as agents do then.
		if len(text) > 0 && strings.HasPrefix(text[0], "use up the limit") {
			a.mu.Lock()
			a.prompts = 5
			a.mu.Unlock()
			q := a.quota()
			_ = a.conn.Notify("quota/status_update", q)
			return nil, &acp.Error{Code: acp.CodeQuotaExceeded, Message: "You've hit your 5-hour limit.",
				Data: json.RawMessage(`{"poolId":"plan","meterId":"five_hour"}`)}
		}
		tctx, cancel := context.WithCancel(ctx)
		a.mu.Lock()
		s.turn++
		s.cancel = cancel
		turn, mode := s.turn, s.mode
		a.mu.Unlock()
		defer cancel()
		reason := a.turn(tctx, p.SessionID, s, turn, mode, strings.Join(text, " "))
		a.mu.Lock()
		a.prompts++
		a.mu.Unlock()
		_ = a.conn.Notify("quota/status_update", a.quota())
		return map[string]any{"stopReason": reason}, nil
	}
	return nil, &acp.Error{Code: acp.CodeMethodNotFound, Message: "method not found: " + method}
}

func (s *session) config() []map[string]any {
	sel := func(id, name, category, cur string, values ...string) map[string]any {
		var opts []map[string]string
		for _, v := range values {
			opts = append(opts, map[string]string{"value": v, "name": strings.ToUpper(v[:1]) + v[1:]})
		}
		return map[string]any{"id": id, "name": name, "category": category, "type": "select", "currentValue": cur, "options": opts}
	}
	return []map[string]any{
		sel("model", "Model", "model", s.model, "small", "large"),
		sel("effort", "Effort", "thought_level", s.effort, "low", "high"),
	}
}

func (a *agent) usage(sid string, s *session, add int) {
	a.mu.Lock()
	if s.used += add; add < 0 {
		s.used = 1000
	}
	used := s.used
	a.mu.Unlock()
	a.update(sid, map[string]any{"sessionUpdate": "usage_update", "used": used, "size": 40000})
}

// quota is a pretend plan: each prompt uses a fifth of the 5-hour limit.
func (a *agent) quota() map[string]any {
	a.mu.Lock()
	used := min(100, 20*a.prompts)
	a.mu.Unlock()
	status := "ok"
	if used >= 100 {
		status = "exceeded"
	} else if used >= 80 {
		status = "warning"
	}
	reset := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	return map[string]any{"pools": []any{map[string]any{"poolId": "plan", "label": "Plan usage", "state": "available", "meters": []any{
		map[string]any{"meterId": "five_hour", "label": "5-hour limit", "usedPercent": used, "window": "PT5H", "resetsAt": reset, "status": status},
		map[string]any{"meterId": "seven_day", "label": "Weekly limit", "usedPercent": used / 4, "window": "P7D", "status": "ok"},
	}}}}
}

func (a *agent) get(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *agent) update(sid string, u map[string]any) {
	_ = a.conn.Notify("session/update", map[string]any{"sessionId": sid, "update": u})
}

func (a *agent) stream(ctx context.Context, sid, kind, text string) bool {
	for _, w := range strings.SplitAfter(text, " ") {
		if ctx.Err() != nil {
			return false
		}
		a.update(sid, map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": w}})
		time.Sleep(a.Delay)
	}
	return true
}

func (a *agent) turn(ctx context.Context, sid string, s *session, turn int, mode, prompt string) string {
	if strings.TrimSpace(prompt) == "/compact" {
		a.usage(sid, s, -1)
		a.stream(ctx, sid, "agent_message_chunk", "Compacted the conversation.")
		return "end_turn"
	}
	a.usage(sid, s, 20000)
	if !a.stream(ctx, sid, "agent_thought_chunk", fmt.Sprintf("The user asked: %q. I'll write it to a file, then answer.", prompt)) {
		return "cancelled"
	}
	plan := func(st1, st2, st3 string) {
		a.update(sid, map[string]any{"sessionUpdate": "plan", "entries": []map[string]string{
			{"content": "Write the prompt to a file", "priority": "high", "status": st1},
			{"content": "Run a command if asked", "priority": "medium", "status": st2},
			{"content": "Reply", "priority": "medium", "status": st3},
		}})
	}
	plan("in_progress", "pending", "pending")

	file := filepath.Join(s.cwd, fmt.Sprintf("echo-%d.txt", turn))
	old, _ := os.ReadFile(file)
	content := prompt + "\n"
	toolID := fmt.Sprintf("edit-%d", turn)
	tool := map[string]any{
		"toolCallId": toolID, "title": "Write " + filepath.Base(file), "kind": "edit", "status": "pending",
		"locations": []map[string]string{{"path": file}},
		"rawInput":  map[string]string{"path": file, "content": content},
	}
	a.update(sid, merge(map[string]any{"sessionUpdate": "tool_call"}, tool))
	if mode != "yolo" {
		var res struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		err := a.conn.Call(ctx, "session/request_permission", map[string]any{
			"sessionId": sid,
			"toolCall":  tool,
			"options": []map[string]string{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
			},
		}, &res)
		if err != nil || res.Outcome.Outcome == "cancelled" || ctx.Err() != nil {
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "failed"})
			return "cancelled"
		}
		if res.Outcome.OptionID == "always" {
			a.mu.Lock()
			s.mode = "yolo"
			a.mu.Unlock()
			a.update(sid, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "yolo"})
		}
		if res.Outcome.OptionID == "reject" {
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "failed",
				"content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": "Rejected by the user."}}}})
			plan("completed", "pending", "in_progress")
			a.stream(ctx, sid, "agent_message_chunk", "Okay, I won't write the file. ")
			return "end_turn"
		}
	}
	a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "in_progress"})
	werr := os.WriteFile(file, []byte(content), 0o644)
	upd := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "completed"}
	if werr != nil {
		upd["status"] = "failed"
		upd["content"] = []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": werr.Error()}}}
	} else {
		diff := map[string]any{"type": "diff", "path": file, "newText": content}
		if old != nil {
			diff["oldText"] = string(old)
		}
		upd["content"] = []map[string]any{diff}
	}
	a.update(sid, upd)
	plan("completed", "in_progress", "pending")

	if strings.Contains(strings.ToLower(prompt), "run") {
		runID := fmt.Sprintf("run-%d", turn)
		cmdline := "uname -a && id && ls"
		a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": runID, "title": cmdline, "kind": "execute", "status": "in_progress",
			"rawInput": map[string]string{"command": cmdline}})
		out, err := exec.CommandContext(ctx, "sh", "-c", cmdline).CombinedOutput()
		st := "completed"
		if err != nil {
			st = "failed"
		}
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": runID, "status": st,
			"content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": string(out)}}}})
	}
	plan("completed", "completed", "in_progress")
	if !a.stream(ctx, sid, "agent_message_chunk", fmt.Sprintf("I wrote your message to `%s`. You said: **%s**", file, prompt)) {
		return "cancelled"
	}
	plan("completed", "completed", "completed")
	return "end_turn"
}

func merge(a, b map[string]any) map[string]any {
	for k, v := range b {
		a[k] = v
	}
	return a
}

// recordMCP writes the MCP servers that the session got to
// ~/.cot-echo/mcp.json for tests: names only, and whether each value was
// filled in, never the values.
func recordMCP(servers []json.RawMessage) {
	if len(servers) == 0 {
		return
	}
	type pair struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	var out []map[string]any
	for _, raw := range servers {
		var m struct {
			Name    string `json:"name"`
			Type    string `json:"type"`
			Command string `json:"command"`
			URL     string `json:"url"`
			Env     []pair `json:"env"`
			Headers []pair `json:"headers"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		filled := map[string]bool{}
		for _, x := range append(m.Env, m.Headers...) {
			filled[x.Name] = x.Value != "" && !strings.Contains(x.Value, "${")
		}
		if m.Type == "" {
			m.Type = "stdio"
		}
		out = append(out, map[string]any{"name": m.Name, "type": m.Type, "command": m.Command, "url": m.URL, "filled": filled})
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	_ = os.MkdirAll(filepath.Join(home, ".cot-echo"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".cot-echo", "mcp.json"), b, 0o600)
}
