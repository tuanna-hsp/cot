package incus

import "testing"

func TestParseVersion(t *testing.T) {
	cases := map[string][3]int{"6.0.7": {6, 0, 7}, "6.23": {6, 23, 0}, "6.0.0-ubuntu1": {6, 0, 0}}
	for in, want := range cases {
		got, ok := parseVersion(in)
		if !ok || got != want {
			t.Errorf("parseVersion(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "x", "6"} {
		if _, ok := parseVersion(in); ok {
			t.Errorf("parseVersion(%q) should fail", in)
		}
	}
	if !versionLess([3]int{6, 0, 0}, MinIncusVersion) || versionLess([3]int{6, 0, 7}, MinIncusVersion) || versionLess([3]int{6, 23, 0}, MinIncusVersion) {
		t.Error("versionLess wrong")
	}
}
