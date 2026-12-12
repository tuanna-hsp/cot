// Package ident validates the identifiers Twinbox accepts from clients.
//
// Every user, template, snapshot label, sandbox and harness name ends up in an
// Incus instance name, a filesystem path or both, so they are restricted to a
// conservative hostname-safe alphabet.
package ident

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
)

var re = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// Valid reports whether s is an acceptable identifier.
func Valid(s string) bool { return re.MatchString(s) && s[len(s)-1] != '-' }

// Check returns an error naming kind if s is not a valid identifier.
func Check(kind, s string) error {
	if !Valid(s) {
		return fmt.Errorf("invalid %s %q: use 1-31 lowercase letters, digits and dashes, starting with a letter", kind, s)
	}
	return nil
}

// Random returns n random bytes, hex encoded.
func Random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
