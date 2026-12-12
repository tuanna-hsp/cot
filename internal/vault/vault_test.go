package vault

import (
	"path/filepath"
	"testing"
)

func TestPathRejectsTraversalAndPaths(t *testing.T) {
	v := Vault{Root: "/var/lib/twinbox/auth"}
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
	v := Vault{Root: "/var/lib/twinbox/auth"}
	p, err := v.Path("alice", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/var/lib/twinbox/auth", "alice", "codex"); p != want {
		t.Fatalf("got %q want %q", p, want)
	}
}
