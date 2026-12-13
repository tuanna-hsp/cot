// Package seal encrypts small values for storage, with a key that is kept in
// a file apart from them.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Box seals and opens values. The zero value refuses to.
type Box struct {
	aead cipher.AEAD
	key  []byte
}

// ErrNoKey is returned by a Box without a key.
var ErrNoKey = errors.New("the key for secrets is not available")

// Open loads the key at path. If there is none, it makes one if create is
// set, else it returns fs.ErrNotExist.
func Open(path string, create bool) (Box, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		b, err = newKey(path)
	}
	if err != nil {
		return Box{}, err
	}
	if st, err := os.Stat(path); err != nil {
		return Box{}, err
	} else if st.Mode().Perm()&0o077 != 0 {
		return Box{}, fmt.Errorf("%s can be read by other users; run chmod 600 on it", path)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != 32 {
		return Box{}, fmt.Errorf("%s does not hold a key", path)
	}
	return New(key)
}

func newKey(path string) ([]byte, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	b := []byte(hex.EncodeToString(key) + "\n")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(b)
	return b, errors.Join(err, f.Sync(), f.Close())
}

// New uses a 32-byte key (AES-256-GCM).
func New(key []byte) (Box, error) {
	c, err := aes.NewCipher(key)
	if err != nil {
		return Box{}, err
	}
	a, err := cipher.NewGCM(c)
	return Box{aead: a, key: key}, err
}

// Derive returns a key for another use, such as a MAC, that is the same as
// long as the box's key is.
func (b Box) Derive(label string) ([]byte, error) {
	if b.aead == nil {
		return nil, ErrNoKey
	}
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte("cot-derive:" + label))
	return m.Sum(nil), nil
}

// Seal encrypts v. The same label is needed to open it, so that a stored
// value cannot be passed off as another one.
func (b Box) Seal(label, v string) ([]byte, error) {
	if b.aead == nil {
		return nil, ErrNoKey
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(v), []byte(label)), nil
}

// Open decrypts a sealed value.
func (b Box) Open(label string, sealed []byte) (string, error) {
	if b.aead == nil {
		return "", ErrNoKey
	}
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("sealed value is too short")
	}
	v, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(label))
	return string(v), err
}
