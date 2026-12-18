package incus

import (
	"slices"
	"strings"
	"testing"
)

func TestDockerForwardRules(t *testing.T) {
	rules := dockerForwardRules([]string{"incusbr0", "twbxbr0"}, []string{"203.0.113.0/24", "fd00::/8"})
	var lines []string
	for _, r := range rules {
		lines = append(lines, strings.Join(r, " "))
	}
	all := strings.Join(lines, "\n")

	// Replies come first, then every refusal before the bridge's accept.
	if !strings.HasPrefix(all, "-o incusbr0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT\n-o twbxbr0 ") {
		t.Errorf("replies are not accepted first:\n%s", all)
	}
	for _, br := range []string{"incusbr0", "twbxbr0"} {
		accept := slices.Index(lines, "-i "+br+" -j ACCEPT")
		if accept < 0 {
			t.Fatalf("%s has no accept rule:\n%s", br, all)
		}
		for _, c := range append(privateCIDRs, "203.0.113.0/24") {
			i := slices.Index(lines, "-d "+c+" -i "+br+" -j RETURN")
			if i < 0 || i > accept {
				t.Errorf("%s does not refuse %s before accepting:\n%s", br, c, all)
			}
		}
	}
	if strings.Contains(all, "fd00::/8") {
		t.Errorf("IPv6 range in an IPv4 chain:\n%s", all)
	}
}

func TestSameRules(t *testing.T) {
	want := dockerForwardRules([]string{"twbxbr0"}, nil)
	listing := "-N " + DockerChain + "\n"
	for _, r := range want {
		listing += "-A " + DockerChain + " " + strings.Join(r, " ") + "\n"
	}
	if !sameRules(listing, want) {
		t.Error("identical listing reported as different")
	}
	if sameRules("-N "+DockerChain+"\n", want) {
		t.Error("empty chain reported as the same")
	}
	if sameRules(strings.Replace(listing, "10.0.0.0/8", "10.0.0.0/16", 1), want) {
		t.Error("changed rule reported as the same")
	}
}
