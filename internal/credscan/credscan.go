// Package credscan looks for credentials that must never be baked into a
// shared Snapshot (FR-1.4).
//
// The scan runs on the runner host against the *snapshot's* read-only rootfs,
// not via exec inside the Environment: Incus refuses exec into a frozen instance,
// and scanning the immutable snapshot removes the race between "scan" and
// "snapshot" entirely.
package credscan

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Rule matches a path relative to a home directory.
type Rule struct {
	Glob string
	// Contains, if non-empty, requires the file to contain one of these
	// substrings (used for files that are only sensitive when they hold auth).
	Contains []string
	Why      string
}

// DefaultRules covers the harnesses and tools Cot knows about.
var DefaultRules = []Rule{
	{Glob: ".claude/.credentials.json", Why: "Claude Code OAuth credentials"},
	{Glob: ".codex/auth.json", Why: "Codex credentials"},
	{Glob: ".config/cursor/auth.json", Why: "Cursor credentials"},
	{Glob: ".gemini/antigravity-cli/antigravity-oauth-token-unified", Why: "Antigravity credentials"},
	{Glob: ".gemini/oauth_creds.json", Why: "Gemini CLI credentials"},
	{Glob: ".local/share/opencode/auth.json", Why: "OpenCode credentials"},
	{Glob: ".local/share/opencode/opencode.db", Why: "OpenCode conversations and logins"},
	{Glob: ".config/gh/hosts.yml", Contains: []string{"oauth_token"}, Why: "GitHub CLI token"},
	{Glob: ".ssh/id_*", Why: "SSH private key"},
	{Glob: ".docker/config.json", Contains: []string{`"auth"`, `"auths": {"`}, Why: "Docker registry auth"},
	{Glob: ".git-credentials", Why: "Git stored credentials"},
	{Glob: ".netrc", Why: "netrc credentials"},
	{Glob: ".npmrc", Contains: []string{"_authToken", "_auth="}, Why: "npm token"},
	{Glob: ".aws/credentials", Why: "AWS credentials"},
	{Glob: ".config/gcloud/credentials.db", Why: "gcloud credentials"},
	{Glob: ".bash_history", Why: "shell history (may contain secrets)"},
	{Glob: ".zsh_history", Why: "shell history (may contain secrets)"},
}

// Finding is one offending file, relative to the rootfs.
type Finding struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// Scan inspects /root and every /home/* directory under rootfs.
func Scan(rootfs string, rules []Rule) ([]Finding, error) {
	homes := []string{filepath.Join(rootfs, "root")}
	entries, err := os.ReadDir(filepath.Join(rootfs, "home"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			homes = append(homes, filepath.Join(rootfs, "home", e.Name()))
		}
	}

	var out []Finding
	for _, home := range homes {
		for _, r := range rules {
			matches, err := filepath.Glob(filepath.Join(home, r.Glob))
			if err != nil {
				return nil, err
			}
			for _, m := range matches {
				if strings.HasSuffix(m, ".pub") {
					continue
				}
				fi, err := os.Lstat(m)
				if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
					continue
				}
				if len(r.Contains) > 0 && !fileContainsAny(m, r.Contains) {
					continue
				}
				rel, _ := filepath.Rel(rootfs, m)
				out = append(out, Finding{Path: "/" + filepath.ToSlash(rel), Why: r.Why})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func fileContainsAny(p string, needles []string) bool {
	b, err := fs.ReadFile(os.DirFS(filepath.Dir(p)), filepath.Base(p))
	if err != nil {
		return false
	}
	for _, n := range needles {
		if bytes.Contains(b, []byte(n)) {
			return true
		}
	}
	return false
}
