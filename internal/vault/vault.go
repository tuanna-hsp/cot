// Package vault manages per-user credential directories on the runner host.
//
// Callers never pass filesystem paths. The runner
// derives every vault path from (owner_user_id, harness) and rejects anything
// that is not a plain identifier, so an API-layer bug cannot mount another
// user's vault (architecture §3.2, ADR 3).
package vault

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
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

// Export reads the named credential files of a user's harness. A sandbox can
// write there, so it follows no links. Missing files are left out.
func (v Vault) Export(userID, harness string, names []string) (map[string][]byte, error) {
	p, err := v.Path(userID, harness)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, name := range names {
		if filepath.Base(name) != name || name == "." || name == ".." {
			return nil, fmt.Errorf("vault: invalid file name %q", name)
		}
		f, err := os.OpenFile(filepath.Join(p, name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		st, err := f.Stat()
		if err == nil && !st.Mode().IsRegular() {
			err = fmt.Errorf("vault: %s is not a file", name)
		}
		var b []byte
		if err == nil {
			b, err = io.ReadAll(io.LimitReader(f, maxFile+1))
		}
		f.Close()
		if err != nil {
			return nil, err
		}
		if len(b) > maxFile {
			return nil, fmt.Errorf("vault: %s is larger than %d MiB", name, maxFile>>20)
		}
		out[name] = b
	}
	return out, nil
}

// maxFile bounds one credential file.
const maxFile = 8 << 20

// Import writes credential files as Export read them; a nil value deletes
// the file. Other files stay.
func (v Vault) Import(userID, harness string, files map[string][]byte) error {
	for name, b := range files {
		if b == nil {
			p, err := v.Path(userID, harness)
			if err != nil {
				return err
			}
			if filepath.Base(name) != name || name == "." || name == ".." {
				return fmt.Errorf("vault: invalid file name %q", name)
			}
			if err := os.Remove(filepath.Join(p, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := v.WriteFile(userID, harness, name, b); err != nil {
			return err
		}
	}
	return nil
}
