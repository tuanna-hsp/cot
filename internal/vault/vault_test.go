package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathRejectsTraversalAndPaths(t *testing.T) {
	v := Vault{Root: "/var/lib/cot/auth"}
	bad := [][2]string{
		{"../bob", "claude"},
		{"alice/../bob", "claude"},
		{"/etc", "claude"},
		{"alice", "../../bob/claude"},
		{"Alice", "claude"},
		{"", "claude"},
		{"alice", ""},
		{"alice", "claude/.."},
	}
	for _, c := range bad {
		if p, err := v.Path(c[0], c[1]); err == nil {
			t.Errorf("Path(%q,%q) = %q, want error", c[0], c[1], p)
		}
	}
}

func TestPathDerivation(t *testing.T) {
	v := Vault{Root: "/var/lib/cot/auth"}
	p, err := v.Path("alice", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/var/lib/cot/auth", "alice", "codex"); p != want {
		t.Fatalf("got %q want %q", p, want)
	}
}

func TestExportFollowsNoLinks(t *testing.T) {
	v := Vault{Root: t.TempDir()}
	p, err := v.Path("alice", "codex")
	if err != nil {
		t.Fatal(err)
	}
	// What a sandbox could leave in its mounted vault.
	secret := filepath.Join(t.TempDir(), "shadow")
	must(t, os.WriteFile(secret, []byte("host secret"), 0o600))
	must(t, os.MkdirAll(p, 0o700))
	must(t, os.WriteFile(filepath.Join(p, "auth.json"), []byte("{}"), 0o600))
	must(t, os.Symlink(secret, filepath.Join(p, "config.toml")))
	if _, err := v.Export("alice", "codex", []string{"auth.json", "config.toml"}); err == nil {
		t.Fatal("exported through a link")
	}
	files, err := v.Export("alice", "codex", []string{"auth.json", "missing"})
	if err != nil || len(files) != 1 || string(files["auth.json"]) != "{}" {
		t.Fatalf("export: %v %v", files, err)
	}
	if _, err := v.Export("alice", "codex", []string{"../bob/codex/auth.json"}); err == nil {
		t.Fatal("exported a path")
	}
}

func TestImport(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("Import gives the files to uid 1000: run as root")
	}
	v := Vault{Root: t.TempDir()}
	must(t, v.WriteFile("alice", "codex", "auth.json", []byte("old")))
	must(t, v.WriteFile("alice", "codex", "history", []byte("kept")))
	must(t, v.Import("alice", "codex", map[string][]byte{"auth.json": nil, "config.toml": []byte("x")}))
	files, err := v.Export("alice", "codex", []string{"auth.json", "config.toml", "history"})
	if err != nil || len(files) != 2 || string(files["config.toml"]) != "x" || string(files["history"]) != "kept" {
		t.Fatalf("after import: %v %v", files, err)
	}
	if err := v.Import("alice", "codex", map[string][]byte{"../escape": []byte("x")}); err == nil {
		t.Fatal("imported a path outside the vault")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
