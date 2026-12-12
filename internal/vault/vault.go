// Package vault manages per-user credential directories on the runner host.
//
// Callers never pass filesystem paths. The runner
// derives every vault path from (owner_user_id, harness) and rejects anything
// that is not a plain identifier, so an API-layer bug cannot mount another
// user's vault (architecture §3.2, ADR 3).
package vault

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// SandboxUID is the uid the harness runs as inside every sandbox ("dev").
// With idmapped (shift=true) mounts the vault is owned by this *unshifted* uid
// on the host, independent of each sandbox's isolated idmap range.
const SandboxUID = 1000

var ident = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// Vault is rooted at e.g. /var/lib/cot/auth.
type Vault struct{ Root string }

// Path returns the vault directory for one user's harness credentials.
func (v Vault) Path(userID, harness string) (string, error) {
	if !ident.MatchString(userID) {
		return "", fmt.Errorf("vault: invalid user id %q", userID)
	}
	if !ident.MatchString(harness) {
		return "", fmt.Errorf("vault: invalid harness %q", harness)
	}
	return filepath.Join(v.Root, userID, harness), nil
}

// Ensure creates the vault directory with the intended permission layout:
//
//	<root>                0700 root   - nothing below is reachable by non-root host uids
//	<root>/<user>         0700 root
//	<root>/<user>/<h>     0700 1000   - mounted into the owner's sandboxes with shift=true
func (v Vault) Ensure(userID, harness string) (string, error) {
	p, err := v.Path(userID, harness)
	if err != nil {
		return "", err
	}
	for _, d := range []string{v.Root, filepath.Dir(p)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(p, 0o700); err != nil {
		return "", err
	}
	if err := os.Chown(p, SandboxUID, SandboxUID); err != nil {
		return "", err
	}
	return p, os.Chmod(p, 0o700)
}

// WriteFile stores a credential file in a user's vault, owned by SandboxUID.
func (v Vault) WriteFile(userID, harness, name string, data []byte) error {
	p, err := v.Ensure(userID, harness)
	if err != nil {
		return err
	}
	if filepath.Base(name) != name || name == "." || name == ".." {
		return fmt.Errorf("vault: invalid file name %q", name)
	}
	f := filepath.Join(p, name)
	if err := os.WriteFile(f, data, 0o600); err != nil {
		return err
	}
	return os.Chown(f, SandboxUID, SandboxUID)
}

// WipeUser removes all credentials of a user (offboarding).
func (v Vault) WipeUser(userID string) error {
	if !ident.MatchString(userID) {
		return fmt.Errorf("vault: invalid user id %q", userID)
	}
	return os.RemoveAll(filepath.Join(v.Root, userID))
}

// ReadFile reads a credential file from a user's vault. A missing file returns
// os.ErrNotExist.
func (v Vault) ReadFile(userID, harness, name string) ([]byte, error) {
	p, err := v.Path(userID, harness)
	if err != nil {
		return nil, err
	}
	if filepath.Base(name) != name || name == "." || name == ".." {
		return nil, fmt.Errorf("vault: invalid file name %q", name)
	}
	return os.ReadFile(filepath.Join(p, name))
}

// HasFile reports whether a user's vault has a credential file. The directory
// may be writable from a sandbox, so it does not follow links.
func (v Vault) HasFile(userID, harness, name string) bool {
	p, err := v.Path(userID, harness)
	if err != nil || filepath.Base(name) != name {
		return false
	}
	st, err := os.Lstat(filepath.Join(p, name))
	return err == nil && st.Mode().IsRegular()
}

// RemoveHarness deletes one harness's credentials for a user.
func (v Vault) RemoveHarness(userID, harness string) error {
	p, err := v.Path(userID, harness)
	if err != nil {
		return err
	}
	return os.RemoveAll(p)
}
