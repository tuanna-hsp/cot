package credscan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScan(t *testing.T) {
	root := t.TempDir()
	write(t, root, "root/.codex/auth.json", `{"OPENAI_API_KEY":"sk-x"}`)
	write(t, root, "home/dev/.ssh/id_ed25519", "PRIVATE")
	write(t, root, "home/dev/.ssh/id_ed25519.pub", "public")
	write(t, root, "home/dev/.config/gh/config.yml", "git_protocol: https")
	write(t, root, "home/dev/.config/gh/hosts.yml", "github.com:\n  git_protocol: https\n") // no token: fine
	write(t, root, "home/dev/.docker/config.json", `{"auths": {}}`)                         // no auth: fine
	write(t, root, "home/dev/.npmrc", "//registry.npmjs.org/:_authToken=abc")
	write(t, root, "home/dev/.claude/settings.json", "{}") // settings are not credentials

	got, err := Scan(root, DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/home/dev/.npmrc", "/home/dev/.ssh/id_ed25519", "/root/.codex/auth.json"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want paths %v", got, want)
	}
	// The UI and the CLI read these names.
	if b, _ := json.Marshal(got[0]); string(b) != `{"path":"/home/dev/.npmrc","why":"npm token"}` {
		t.Errorf("finding as JSON: %s", b)
	}
	for i := range want {
		if got[i].Path != want[i] {
			t.Errorf("finding %d = %s, want %s", i, got[i].Path, want[i])
		}
	}
}
