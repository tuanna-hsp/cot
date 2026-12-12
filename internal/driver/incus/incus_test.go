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

func TestDropTo(t *testing.T) {
	if got := dropTo(0, []string{"id"}); len(got) != 1 {
		t.Errorf("root: %v", got)
	}
	got := dropTo(1000, []string{"id", "-G"})
	want := []string{"setpriv", "--reuid=1000", "--regid=1000", "--init-groups", "--", "id", "-G"}
	if len(got) != len(want) {
		t.Fatalf("dropTo = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dropTo = %v", got)
		}
	}
}
