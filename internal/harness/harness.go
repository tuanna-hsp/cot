// Package harness is the registry of agent CLIs Cot knows about and of
// their Credential Adapters: how a user's credentials reach a Sandbox.
//
// Defaults follow poc/FINDINGS.md §3.4: Claude Code and gh use long-lived
// tokens (env_token); Codex mounts its config dir (dir_mount_rw) so ChatGPT
// logins and refreshes persist in the owner's vault.
package harness

import (
	"fmt"
	"sort"
)

// Strategy is how credentials are delivered into a Sandbox.
type Strategy string

const (
	// EnvToken injects a token from the vault into the harness environment,
	// in memory only.
	EnvToken Strategy = "env_token"
	// DirMountRW mounts the vault directory at AuthMountRoot/<harness>
	// (shift=true) and points the CLI at it with ConfigDirEnv.
	DirMountRW Strategy = "dir_mount_rw"
	// CopyInWriteback copies the vault directory in on start and back on stop.
	// Used automatically for DirMountRW when the host can't do idmapped mounts.
	CopyInWriteback Strategy = "copy_in_writeback"
	// None: the harness needs no credentials (the built-in echo agent).
	None Strategy = "none"
)

// AuthMountRoot is the neutral in-sandbox mount point for credentials. It must
// not be under /run or /tmp: systemd mounts a tmpfs there at boot.
const AuthMountRoot = "/opt/cot/auth"

// TokenFile is the vault file holding an env_token credential.
const TokenFile = "token"

// Harness describes one agent CLI and its Credential Adapter.
type Harness struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Strategy    Strategy `json:"strategy"`
	// TokenEnv is the variable set to the token for EnvToken.
	TokenEnv string `json:"token_env,omitempty"`
	// TokenPrefix is how every valid token starts, when the format is fixed.
	TokenPrefix string `json:"token_prefix,omitempty"`
	// ConfigDirEnv is the variable pointing the CLI at its config dir for
	// DirMountRW / CopyInWriteback.
	ConfigDirEnv string `json:"config_dir_env,omitempty"`
	// LoginFile is the file in ConfigDirEnv that exists while logged in.
	LoginFile string `json:"-"`
	// LoginHint tells the user how to obtain the credential.
	LoginHint string `json:"login_hint,omitempty"`
	// StatusCmd verifies the credential inside a sandbox (Milestone 2).
	StatusCmd []string `json:"status_cmd,omitempty"`
	// ACPCommand starts the harness's Agent Client Protocol adapter inside a
	// sandbox. Harnesses without one are credentials only (e.g. gh).
	ACPCommand []string `json:"acp_command,omitempty"`
	// InstallHint tells a template maintainer how to install the adapter.
	InstallHint string `json:"install_hint,omitempty"`
}

// Agent reports whether the harness can run sessions.
func (h Harness) Agent() bool { return len(h.ACPCommand) > 0 }

// Credentialed reports whether the harness stores user credentials.
func (h Harness) Credentialed() bool { return h.Strategy != None }

// MountPath is where a DirMountRW/CopyInWriteback harness's vault appears.
func (h Harness) MountPath() string { return AuthMountRoot + "/" + h.ID }

// UsesDir reports whether the harness's credentials live in a directory that
// is mounted or copied into the Sandbox.
func (h Harness) UsesDir() bool { return h.Strategy == DirMountRW || h.Strategy == CopyInWriteback }

var builtin = []Harness{
	{
		ID: "claude", DisplayName: "Claude Code", Strategy: EnvToken,
		TokenEnv:    "CLAUDE_CODE_OAUTH_TOKEN",
		TokenPrefix: "sk-ant-oat",
		LoginHint:   "Run `claude setup-token` in a terminal and finish the login in the browser. Then add the token it prints at the end (it starts with `sk-ant-oat`), not the code from the browser page.",
		StatusCmd:   []string{"claude", "auth", "status"},
		ACPCommand:  []string{"claude-agent-acp"},
		InstallHint: "npm install -g @agentclientprotocol/claude-agent-acp",
	},
	{
		ID: "codex", DisplayName: "Codex", Strategy: DirMountRW,
		ConfigDirEnv: "CODEX_HOME",
		LoginFile:    "auth.json",
		LoginHint:    "Run `codex login --device-auth` in the terminal of any session. The login is kept in your vault for all your sessions.",
		StatusCmd:    []string{"codex", "login", "status"},
		ACPCommand:   []string{"codex-acp"},
		InstallHint:  "npm install -g @agentclientprotocol/codex-acp",
	},
	{
		ID: "openai", DisplayName: "OpenAI API key (Codex, other tools)", Strategy: EnvToken,
		TokenEnv:  "OPENAI_API_KEY",
		LoginHint: "Create an API key at platform.openai.com and add it here. Codex and other tools in your sessions use it.",
	},
	{
		ID: "gh", DisplayName: "GitHub CLI / git over HTTPS", Strategy: EnvToken,
		TokenEnv:  "GH_TOKEN",
		LoginHint: "Create a fine-grained token for your repositories with read and write access to Contents and Pull requests, then add it here. Cot uses it to list and clone repositories, push, and open pull requests.",
		StatusCmd: []string{"gh", "auth", "status"},
	},
	{
		ID: "echo", DisplayName: "Echo (test agent, no AI)", Strategy: None,
		ACPCommand: []string{"/usr/local/bin/cot-agent", "acp-echo"},
		LoginHint:  "Built in: needs no credentials.",
	},
}

// Registry is a set of harnesses keyed by ID.
type Registry map[string]Harness

// Builtin returns the default registry.
func Builtin() Registry {
	r := Registry{}
	for _, h := range builtin {
		r[h.ID] = h
	}
	return r
}

// Get returns a harness or an error naming the known ones.
func (r Registry) Get(id string) (Harness, error) {
	h, ok := r[id]
	if !ok {
		return Harness{}, fmt.Errorf("unknown harness %q (known: %v)", id, r.IDs())
	}
	return h, nil
}

// IDs lists harness IDs in order.
func (r Registry) IDs() []string {
	ids := make([]string, 0, len(r))
	for id := range r {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// List returns all harnesses sorted by ID.
func (r Registry) List() []Harness {
	out := make([]Harness, 0, len(r))
	for _, id := range r.IDs() {
		out = append(out, r[id])
	}
	return out
}
