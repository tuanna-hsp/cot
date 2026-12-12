package ident

import "testing"

func TestValid(t *testing.T) {
	for _, s := range []string{"alice", "my-app", "a", "v2", "a123456789012345678901234567890"} {
		if !Valid(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", "Alice", "1abc", "-a", "a-", "a_b", "a/b", "../x", "a.b", "a1234567890123456789012345678901"} {
		if Valid(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}
