package hub

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/seal"
	"github.com/tuanna-hsp/cot/internal/vault"
)

func TestVaultIsSealed(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("the vault gives files to uid 1000: run as root")
	}
	box, _ := seal.New(bytes.Repeat([]byte{7}, 32))
	root := t.TempDir()
	r := &Runner{Name: "cloud", Vault: vault.Vault{Root: root}, Box: box}
	ctx := context.Background()
	login := []byte(`{"token":"sk-live-123"}`)
	if err := r.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": login, "old": nil}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "alice", "codex", "auth.json"))
	if err != nil || bytes.Contains(raw, []byte("sk-live")) {
		t.Fatalf("stored in the clear: %q %v", raw, err)
	}
	got, err := r.ExportVault(ctx, "alice", "codex", []string{"auth.json", "missing"})
	if err != nil || len(got) != 1 || !bytes.Equal(got["auth.json"], login) {
		t.Fatalf("%q %v", got, err)
	}
	if b, err := r.ReadVaultFile(ctx, "alice", "codex", "auth.json"); err != nil || !bytes.Equal(b, login) {
		t.Fatalf("%q %v", b, err)
	}
	// Sealed for one place: a file moved to another user does not open.
	if err := os.MkdirAll(filepath.Join(root, "bob", "codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bob", "codex", "auth.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadVaultFile(ctx, "bob", "codex", "auth.json"); err == nil {
		t.Fatal("alice's login opened as bob's")
	}
}

func TestNoSandboxes(t *testing.T) {
	r := &Runner{Name: "cloud"}
	ctx := context.Background()
	if err := r.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Ref: "e"}); !errors.Is(err, ErrNoSandboxes) {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, "e"); !errors.Is(err, runner.ErrNotFound) {
		t.Fatal(err)
	}
	if info, _ := r.Capabilities(ctx); info.Driver != Driver {
		t.Fatal(info)
	}
}
