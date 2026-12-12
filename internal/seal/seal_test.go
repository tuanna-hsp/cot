package seal

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestSeal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc", "key")
	if _, err := Open(path, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing key: %v", err)
	}
	a, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Seal("x", "hunter2")
	if err != nil || bytes.Contains(s, []byte("hunter2")) {
		t.Fatalf("%q %v", s, err)
	}
	b, err := Open(path, true) // the same key again
	if err != nil {
		t.Fatal(err)
	}
	if v, err := b.Open("x", s); err != nil || v != "hunter2" {
		t.Fatalf("%q %v", v, err)
	}
	if _, err := b.Open("y", s); err == nil {
		t.Fatal("opened as another value")
	}
	other, _ := New(make([]byte, 32))
	if _, err := other.Open("x", s); err == nil {
		t.Fatal("opened with another key")
	}
	if _, err := (Box{}).Seal("x", "y"); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, true); err == nil {
		t.Fatal("accepted a key that others can read")
	}
}
