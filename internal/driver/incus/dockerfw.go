package incus

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// DockerChain is the iptables chain cotd hooks into Docker's DOCKER-USER.
const DockerChain = "COT-FORWARD"

// privateCIDRs stay unreachable through the Docker exception: the LAN, other
// Docker networks and the tailnet all trust this machine's address, and
// sandbox traffic leaves with it.
var privateCIDRs = []string{"10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16"}

// dockerForwardRules returns the rules of DockerChain: replies to the bridges,
// and new connections from them to public addresses. Anything else returns
// to DOCKER-USER and so to Docker's own rules, which drop it.
func dockerForwardRules(bridges, extraDeny []string) [][]string {
	var deny []string
	for _, c := range append(slices.Clone(privateCIDRs), extraDeny...) {
		if !strings.Contains(c, ":") { // the chain is IPv4 only
			deny = append(deny, c)
		}
	}
	var rules [][]string
	for _, b := range bridges {
		rules = append(rules, []string{"-o", b, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"})
	}
	for _, b := range bridges {
		for _, c := range deny {
			rules = append(rules, []string{"-d", c, "-i", b, "-j", "RETURN"})
		}
		rules = append(rules, []string{"-i", b, "-j", "ACCEPT"})
	}
	return rules
}

// ensureDockerForward lets the bridges reach the internet on hosts that run
// Docker. Docker sets the FORWARD policy to DROP, which drops all traffic from
// Incus bridges, so environments cannot install anything. It does nothing
// without iptables or a DOCKER-USER chain. Run it again after Docker starts:
// the chain is gone after a reboot until Docker creates it.
func (d *Driver) ensureDockerForward() error {
	ipt, err := exec.LookPath("iptables")
	if err != nil {
		return nil
	}
	run := func(args ...string) (string, error) {
		out, err := exec.Command(ipt, append([]string{"-w"}, args...)...).CombinedOutput()
		return string(out), err
	}
	if _, err := run("-S", "DOCKER-USER"); err != nil {
		return nil
	}
	bridges := slices.Compact([]string{d.cfg.EnvironmentNetwork, d.cfg.SandboxBridge})
	want := dockerForwardRules(bridges, d.cfg.ExtraDenyCIDRs)

	fail := func(err error, out string) error {
		return fmt.Errorf("Docker forward rules: %v: %s (cotd needs root and the iptables Docker uses)", err, strings.TrimSpace(out))
	}
	cur, err := run("-S", DockerChain)
	if err != nil {
		if out, err := run("-N", DockerChain); err != nil {
			return fail(err, out)
		}
		cur = ""
	}
	if !sameRules(cur, want) {
		if out, err := run("-F", DockerChain); err != nil {
			return fail(err, out)
		}
		for _, r := range want {
			if out, err := run(append([]string{"-A", DockerChain}, r...)...); err != nil {
				return fail(err, out)
			}
		}
	}
	if _, err := run("-C", "DOCKER-USER", "-j", DockerChain); err != nil {
		if out, err := run("-I", "DOCKER-USER", "1", "-j", DockerChain); err != nil {
			return fail(err, out)
		}
	}
	return nil
}

// sameRules compares `iptables -S DockerChain` output with the wanted rules,
// so the periodic refresh does not flush the chain under live connections.
// The rules are written in the order iptables prints them.
func sameRules(listing string, want [][]string) bool {
	var got []string
	for _, l := range strings.Split(listing, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(l), "-A "+DockerChain+" "); ok {
			got = append(got, r)
		}
	}
	if len(got) != len(want) {
		return false
	}
	for i, r := range want {
		if got[i] != strings.Join(r, " ") {
			return false
		}
	}
	return true
}
