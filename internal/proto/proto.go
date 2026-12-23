// Package proto is the contract between cotd and cot-agent.
//
// cotd reaches the agent over the sandbox's host Unix socket (an Incus
// proxy device to 127.0.0.1:7701 inside the sandbox). Every call except
// /healthz carries the per-sandbox agent token as a bearer token.
//
// Sessions: the agent runs an ACP harness per session and normalizes its
// output into Events (architecture §4.2). Durable events get a strictly
// increasing per-session Seq and stay in the agent's outbox until cotd
// acknowledges them; ephemeral events (Seq 0, e.g. agent.delta) are only
// streamed live.
package proto

import "encoding/json"

// AgentTokenPath is the root-only file holding the per-sandbox agent token.
const AgentTokenPath = "/etc/cot/agent-token"

// Event kinds (architecture §4.2).
const (
	KindUserMessage     = "user.message"
	KindAgentDelta      = "agent.delta"   // ephemeral
	KindThoughtDelta    = "thought.delta" // ephemeral
	KindAgentMessage    = "agent.message"
	KindAgentThought    = "agent.thought"
	KindAgentPlan       = "agent.plan"
	KindToolStart       = "tool.start"
	KindToolUpdate      = "tool.update"
	KindPermissionReq   = "permission.requested"
	KindPermissionRes   = "permission.resolved"
	KindModeChanged     = "session.mode_changed"
	KindTurnStarted     = "turn.started"
	KindTurnCompleted   = "turn.completed"
	KindTurnFailed      = "turn.failed"
	KindSessionStarted  = "session.started"
	KindSessionEnded    = "session.ended"
	KindSystemNotice    = "system.notice"
	KindCommandsUpdated = "session.commands"
	KindConfigUpdated   = "session.config" // model, effort, ... (ConfigPayload)
	KindUsage           = "session.usage"  // context usage; also sent ephemerally
	KindQuota           = "agent.quota"    // the account's plan limits (QuotaPayload)
	KindAgentSwitched   = "session.agent"  // another agent took over (AgentSwitchedPayload); recorded by cotd
)

// Event is one normalized session event.
type Event struct {
	Seq     int64           `json:"seq"` // agent outbox seq; 0 = ephemeral
	TS      string          `json:"ts"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// StartSessionReq starts a harness session in the agent.
type StartSessionReq struct {
	ID      string            `json:"id"`
	Harness string            `json:"harness"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env,omitempty"` // credentials: memory only, never persisted
	Cwd     string            `json:"cwd"`
	UID     uint32            `json:"uid"`
	// ProviderSessionID resumes an ACP session (session/load) if supported.
	ProviderSessionID string `json:"provider_session_id,omitempty"`
	// AdditionalDirs are further workspace roots besides Cwd, for harnesses
	// that support them.
	AdditionalDirs []string `json:"additional_dirs,omitempty"`
	// ModeID and Config (ACP config option id -> value) are the user's
	// choices, applied before the session accepts prompts.
	ModeID string            `json:"mode_id,omitempty"`
	Config map[string]string `json:"config,omitempty"`
	// AuthMethod is the ACP method to authenticate with if the harness asks for
	// it; "" reports that credentials are missing.
	AuthMethod string `json:"auth_method,omitempty"`
	// MCPServers are passed to the harness in session/new and session/load.
	// ${NAME} in an env or header value is filled in from Env.
	MCPServers []MCPServer `json:"mcp_servers,omitempty"`
	// Environment is the session's environment. With it, the agent gets cot's
	// own MCP server, whose tools read it and propose changes to it.
	Environment *EnvironmentInfo `json:"environment,omitempty"`
}

// EnvironmentInfo is what an agent may know of its session's environment.
type EnvironmentInfo struct {
	Name          string   `json:"name"`
	SetupScript   string   `json:"setup_script"`
	StartupScript string   `json:"startup_script"`
	EgressMode    string   `json:"egress_mode"` // open | allowlist
	EgressAllow   []string `json:"egress_allow"`
	// AlwaysAllowed are hosts that every allowlist includes, such as the agents'.
	AlwaysAllowed []string `json:"always_allowed,omitempty"`
	// Editable says whether the session's owner may change the environment.
	Editable bool `json:"editable"`
}

// EnvironmentChange is a change to the session's environment that the agent
// proposes. Fields that are nil stay as they are.
type EnvironmentChange struct {
	Environment   string    `json:"environment"`
	SetupScript   *string   `json:"setup_script,omitempty"`
	StartupScript *string   `json:"startup_script,omitempty"`
	EgressMode    *string   `json:"egress_mode,omitempty"`
	EgressAllow   *[]string `json:"egress_allow,omitempty"`
	Reason        string    `json:"reason,omitempty"`
}

// Empty reports whether the change changes nothing.
func (c *EnvironmentChange) Empty() bool {
	return c.SetupScript == nil && c.StartupScript == nil && c.EgressMode == nil && c.EgressAllow == nil
}

// Options of an environment change request.
const (
	OptionApply  = "apply"
	OptionReject = "reject"
)

// MCPServer is an MCP server that the agent connects to: a program it starts
// (stdio) or a URL (http).
type MCPServer struct {
	Name    string      `json:"name"`
	Type    string      `json:"type"` // stdio|http
	Command string      `json:"command,omitempty"`
	Args    []string    `json:"args,omitempty"`
	Env     []NameValue `json:"env,omitempty"`
	URL     string      `json:"url,omitempty"`
	Headers []NameValue `json:"headers,omitempty"`
}

// NameValue is an environment variable or HTTP header.
type NameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SessionInfo is the agent's view of a session.
type SessionInfo struct {
	ID                string `json:"id"`
	Harness           string `json:"harness"`
	State             string `json:"state"` // starting|idle|running|waiting_permission|ended
	ProviderSessionID string `json:"provider_session_id,omitempty"`
	LastSeq           int64  `json:"last_seq"`
}

// PromptReq sends a user turn.
type PromptReq struct {
	Text   string  `json:"text"`
	Images []Image `json:"images,omitempty"`
}

// Image is a picture attached to a prompt.
type Image struct {
	MimeType string `json:"mime_type"`
	Data     []byte `json:"data"` // base64 in JSON
}

// PermissionReq answers a permission request. OptionID "" means cancelled.
type PermissionReq struct {
	RequestID string `json:"request_id"`
	OptionID  string `json:"option_id"`
	// Message and Environment answer an environment change: what became of
	// it, and the environment as it is now.
	Message     string           `json:"message,omitempty"`
	Environment *EnvironmentInfo `json:"environment,omitempty"`
}

// ModeReq switches the session mode.
type ModeReq struct {
	ModeID string `json:"mode_id"`
}

// ConfigReq sets a harness config option such as the model.
type ConfigReq struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// ConfigPayload carries the harness's current ACP config options.
type ConfigPayload struct {
	Options json.RawMessage `json:"options"`
}

// UsagePayload is how much of the context window is in use, in tokens.
// QuotaPayload is an agent's ACP quota snapshot: pools of meters, such as a
// plan's 5-hour and weekly limits, with the used percent and reset time.
type QuotaPayload struct {
	Pools json.RawMessage `json:"pools"`
}

type UsagePayload struct {
	Used int64           `json:"used"`
	Size int64           `json:"size"`
	Cost json.RawMessage `json:"cost,omitempty"`
}

// AckReq drops durable events up to Seq from the outbox.
type AckReq struct {
	Seq int64 `json:"seq"`
}

// Payloads of the main event kinds.

// TextPayload carries text (messages, thoughts, deltas, notices).
type TextPayload struct {
	Text  string `json:"text"`
	Level string `json:"level,omitempty"` // notices: info|warn|error
}

// SessionStartedPayload describes a started harness session.
type SessionStartedPayload struct {
	ProviderSessionID string          `json:"provider_session_id"`
	AgentName         string          `json:"agent_name,omitempty"`
	AgentVersion      string          `json:"agent_version,omitempty"`
	Modes             json.RawMessage `json:"modes,omitempty"`           // ACP SessionModeState
	DefaultModeID     string          `json:"default_mode_id,omitempty"` // the mode before the user's choice was applied
	Config            json.RawMessage `json:"config,omitempty"`          // ACP config options
	Resumed           bool            `json:"resumed,omitempty"`
}

// ToolPayload is a tool call start or update (ACP ToolCall / ToolCallUpdate).
type ToolPayload struct {
	ToolCallID string            `json:"tool_call_id"`
	Title      string            `json:"title,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Status     string            `json:"status,omitempty"`
	Content    []ToolContent     `json:"content,omitempty"`
	Locations  []json.RawMessage `json:"locations,omitempty"`
	RawInput   json.RawMessage   `json:"raw_input,omitempty"`
}

// ToolContent is text or a diff produced by a tool call.
type ToolContent struct {
	Type    string  `json:"type"` // text | diff | terminal | other
	Text    string  `json:"text,omitempty"`
	Path    string  `json:"path,omitempty"`
	OldText *string `json:"old_text,omitempty"`
	NewText string  `json:"new_text,omitempty"`
}

// PermissionRequestedPayload is a pending tool approval.
type PermissionRequestedPayload struct {
	RequestID string             `json:"request_id"`
	Tool      ToolPayload        `json:"tool"`
	Options   []PermissionOption `json:"options"`
	// Environment is set when the agent asks, through cot's own tool, to
	// change its environment. cotd applies it when the user picks OptionApply.
	Environment *EnvironmentChange `json:"environment,omitempty"`
}

// PermissionOption is an ACP permission option.
type PermissionOption struct {
	OptionID string `json:"option_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once|allow_always|reject_once|reject_always
}

// PermissionResolvedPayload records the answer.
type PermissionResolvedPayload struct {
	RequestID string `json:"request_id"`
	OptionID  string `json:"option_id,omitempty"` // empty: cancelled
	Outcome   string `json:"outcome"`             // selected|cancelled
}

// AgentSwitchedPayload says which agent took over a session, and why.
type AgentSwitchedPayload struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`           // user | limit
	Limit  string `json:"limit,omitempty"`  // the limit that ran out, such as "5-hour limit"
	Resent bool   `json:"resent,omitempty"` // the failed message went to the new agent
}

// TurnPayload marks turn boundaries.
type TurnPayload struct {
	StopReason string          `json:"stop_reason,omitempty"`
	Error      string          `json:"error,omitempty"`
	Code       int             `json:"code,omitempty"` // the ACP error code of a failed turn
	Data       json.RawMessage `json:"data,omitempty"` // its data, such as the limit that ran out
}

// Ports in the sandbox (GET /v1/ports, GET /v1/dial?port=N). A dial answers
// 101 with "Upgrade: tcp"; from then on the connection is the one to the port.
// It answers 502 if nothing listens there.
const DialUpgrade = "tcp"

// PortsInfo lists the TCP ports that programs in the sandbox listen on.
type PortsInfo struct {
	Ports []int `json:"ports"`
}
