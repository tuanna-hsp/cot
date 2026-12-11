// Command twinbox-poc validates the Milestone 1 assumptions of the Twinbox
// design against a real Incus host. See poc/README.md.
//
//	twinbox-poc spike [--template myapp] [--iterations 5] [--report RESULTS.md] [--keep]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sugetek/twinbox/poc/internal/incusrunner"
	"github.com/sugetek/twinbox/poc/internal/vault"
)

type check struct {
	Area, Name string
	Status     string // PASS, FAIL, WARN (host limitation, not a design failure)
	Detail     string
}

type spike struct {
	r         *incusrunner.Runner
	tpl       string
	forceCopy bool
	checks    []check
	notes     []string
}

func (s *spike) add(area, name string, pass bool, format string, a ...any) {
	st := "PASS"
	if !pass {
		st = "FAIL"
	}
	s.addStatus(area, name, st, format, a...)
}

func (s *spike) warn(area, name, format string, a ...any) {
	s.addStatus(area, name, "WARN", format, a...)
}

func (s *spike) addStatus(area, name, st, format string, a ...any) {
	c := check{Area: area, Name: name, Status: st, Detail: fmt.Sprintf(format, a...)}
	s.checks = append(s.checks, c)
	fmt.Printf("[%s] %s / %s: %s\n", st, area, name, c.Detail)
}

func (s *spike) note(format string, a ...any) {
	n := fmt.Sprintf(format, a...)
	s.notes = append(s.notes, n)
	fmt.Println("  note:", n)
}

func main() {
	if len(os.Args) < 2 || os.Args[1] != "spike" {
		fmt.Fprintln(os.Stderr, "usage: twinbox-poc spike [--template myapp] [--iterations 5] [--report FILE] [--keep]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("spike", flag.ExitOnError)
	tpl := fs.String("template", "myapp", "template instance name")
	iters := fs.Int("iterations", 5, "extra clones for latency stats")
	report := fs.String("report", "", "write markdown report here")
	keep := fs.Bool("keep", false, "keep sandboxes after the run")
	forceCopy := fs.Bool("force-copy-creds", false, "pretend idmapped mounts are unavailable (exercise copy_in_writeback)")
	_ = fs.Parse(os.Args[2:])

	r, err := incusrunner.Connect("default", vault.Vault{Root: "/var/lib/twinbox/auth"})
	must(err)
	s := &spike{r: r, tpl: *tpl, forceCopy: *forceCopy}
	s.run(*iters, *keep)

	failed, warned := 0, 0
	for _, c := range s.checks {
		switch c.Status {
		case "FAIL":
			failed++
		case "WARN":
			warned++
		}
	}
	fmt.Printf("\n%d checks, %d failed, %d warnings\n", len(s.checks), failed, warned)
	if *report != "" {
		must(os.WriteFile(*report, []byte(s.markdown()), 0o644))
		fmt.Println("report written to", *report)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------------------

const (
	simTailscaleIP = "100.100.100.100"
	hostProbePort  = "18080"
)

var users = []string{"alice", "bob"}

func creds() []incusrunner.HarnessCred {
	return []incusrunner.HarnessCred{
		{Harness: "codex", Strategy: incusrunner.DirMountRW, ConfigDirEnv: "CODEX_HOME"},
		{Harness: "gh", Strategy: incusrunner.DirMountRW, ConfigDirEnv: "GH_CONFIG_DIR"},
		{Harness: "claude", Strategy: incusrunner.EnvToken},
	}
}

func (s *spike) run(iters int, keep bool) {
	r := s.r
	ctx := context.Background()

	// -- Capabilities -------------------------------------------------------
	caps, err := r.Capabilities()
	must(err)
	s.add("host", "capabilities", caps.StorageDriver == "btrfs" && caps.IdmappedMount,
		"incus %s, driver %s, storage %s, firewall %s, idmapped mounts %v",
		caps.ServerVersion, caps.Driver, caps.StorageDriver, caps.Firewall, caps.IdmappedMount)

	idmapOK, idmapDetail := r.ProbeIdmappedMounts()
	r.IdmapMounts = idmapOK && !s.forceCopy
	if s.forceCopy {
		s.note("--force-copy-creds: dir_mount_rw harnesses use copy_in_writeback")
	}
	if idmapOK {
		s.add("host", "idmapped mounts usable", true, "%s", idmapDetail)
	} else {
		s.warn("host", "idmapped mounts usable", "Incus reports idmapped_mounts=%v but a real idmapped bind mount fails (%s): falling back to copy_in_writeback credentials and chown-remapped isolated clones", caps.IdmappedMount, idmapDetail)
	}

	// -- Host fixtures: probe listener, simulated Tailscale IP, network ACL ----
	cleanupHost := s.hostFixtures()
	defer cleanupHost()

	deny := []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}
	for _, a := range hostAddrs() {
		deny = append(deny, a+"/32")
	}
	deny = append(deny, incusrunner.SandboxGateway+"/32")
	sort.Strings(deny)
	deny = slices.Compact(deny)
	if err := r.EnsureNetworkPolicy(deny); err != nil {
		s.add("network", "ACL created", false, "%v", err)
	} else {
		s.add("network", "ACL created", true, "egress reject %s", strings.Join(deny, ", "))
	}

	// -- Vaults --------------------------------------------------------------
	for _, u := range users {
		must(r.Vault.WipeUser(u)) // start from a clean vault on every run
		must(r.Vault.WriteFile(u, "codex", "auth.json", []byte(fmt.Sprintf(`{"OPENAI_API_KEY":"sk-fake-%s"}`, u))))
		must(r.Vault.WriteFile(u, "gh", "hosts.yml", []byte(fmt.Sprintf("github.com:\n    oauth_token: gho_fake_%s\n    user: %s\n    git_protocol: https\n", u, u))))
	}

	// -- Template prep: seed DB state, run compose while snapshotting ---------
	res, err := r.Sh(s.tpl, `cd /srv/app && docker compose up -d >/dev/null 2>&1 && for i in $(seq 1 30); do docker compose exec -T db pg_isready -q && break; sleep 1; done;
docker compose exec -T db psql -U postgres -qc "CREATE TABLE IF NOT EXISTS seed(v text); TRUNCATE seed; INSERT INTO seed VALUES ('from-template');"`)
	s.add("template", "compose running + seeded", err == nil && res.Exit == 0, "exit=%d %s", res.Exit, strings.TrimSpace(res.Stderr))

	// -- Credential scan blocks dirty snapshots --------------------------------
	_ = r.DeleteSnapshot(s.tpl, "dirty")
	_, _ = r.Sh(s.tpl, `mkdir -p /root/.codex /home/dev/.ssh && echo '{"OPENAI_API_KEY":"sk-oops"}' > /root/.codex/auth.json && echo KEY > /home/dev/.ssh/id_ed25519`)
	_, err = r.Snapshot(s.tpl, "dirty")
	var se *incusrunner.ScanError
	if errors.As(err, &se) {
		var paths []string
		for _, f := range se.Findings {
			paths = append(paths, f.Path)
		}
		_, _, gerr := r.C.GetInstanceSnapshot(s.tpl, "dirty")
		s.add("snapshot", "credential scan blocks dirty snapshot", gerr != nil,
			"refused, found %s; snapshot discarded=%v", strings.Join(paths, ", "), gerr != nil)
	} else {
		s.add("snapshot", "credential scan blocks dirty snapshot", false, "expected ScanError, got %v", err)
	}
	_, _ = r.Sh(s.tpl, `rm -rf /root/.codex /home/dev/.ssh/id_ed25519`)

	// -- Clean snapshot (frozen while compose + postgres are running) ----------
	_ = r.DeleteSnapshot(s.tpl, "v1")
	st, err := r.Snapshot(s.tpl, "v1")
	s.add("snapshot", "freeze → snapshot → unfreeze → host scan", err == nil,
		"freeze %s, snapshot %s, unfreeze %s, scan %s (err=%v)", ms(st.Freeze), ms(st.Snapshot), ms(st.Unfreeze), ms(st.Scan), err)
	if err != nil {
		return
	}
	tplMID, _ := r.Sh(s.tpl, "cat /etc/machine-id")
	tplSSH, _ := r.Sh(s.tpl, "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d' ' -f2")
	tplDocker, _ := r.Sh(s.tpl, "cat /var/lib/docker/engine-id")

	// -- Clone one sandbox per user --------------------------------------------
	sandboxes := map[string]string{}
	for _, u := range users {
		name := u + "-1"
		if r.Exists(name) {
			_ = r.Delete(name)
		}
		t, err := r.Clone(ctx, incusrunner.CloneReq{
			Name: name, Snapshot: s.tpl + "/v1", Owner: u, Creds: creds(),
			Limits: incusrunner.Limits{CPU: "2", Memory: "2GiB", DiskSize: "10GiB"},
		})
		s.add("clone", "clone "+name, err == nil, "copy %s, generalize %s, start %s, agent %s, total %s (err=%v)",
			ms(t.Copy), ms(t.Generalize), ms(t.Start), ms(t.AgentReady), ms(t.Total), err)
		if err != nil {
			return
		}
		sandboxes[u] = name
	}
	defer func() {
		if keep {
			return
		}
		for _, n := range sandboxes {
			_ = r.Delete(n)
		}
	}()

	// -- Clone latency ---------------------------------------------------------
	var totals, agents []time.Duration
	for i := 0; i < iters; i++ {
		name := fmt.Sprintf("lat-%d", i)
		if r.Exists(name) {
			_ = r.Delete(name)
		}
		t, err := r.Clone(ctx, incusrunner.CloneReq{Name: name, Snapshot: s.tpl + "/v1", Owner: "alice", Creds: creds(),
			Limits: incusrunner.Limits{CPU: "2", Memory: "2GiB", DiskSize: "10GiB"}})
		if err == nil {
			totals = append(totals, t.Total)
			agents = append(agents, t.AgentReady)
		}
		_ = r.Delete(name)
	}
	var shared []time.Duration
	for i := 0; i < iters; i++ {
		name := fmt.Sprintf("lat-shared-%d", i)
		if r.Exists(name) {
			_ = r.Delete(name)
		}
		t, err := r.Clone(ctx, incusrunner.CloneReq{Name: name, Snapshot: s.tpl + "/v1", Owner: "alice", SharedIdmap: true,
			Limits: incusrunner.Limits{CPU: "2", Memory: "2GiB", DiskSize: "10GiB"}})
		if err == nil {
			shared = append(shared, t.Total)
		}
		_ = r.Delete(name)
	}
	if len(totals) > 0 {
		p50 := pct(totals, 50)
		detail := fmt.Sprintf("isolated idmap n=%d total min/p50/max = %s/%s/%s (agent-ready p50 %s)", len(totals), ms(pct(totals, 0)), ms(p50), ms(pct(totals, 100)), ms(pct(agents, 50)))
		if len(shared) > 0 {
			detail += fmt.Sprintf("; shared idmap p50 %s", ms(pct(shared, 50)))
		}
		switch {
		case p50 < 3*time.Second:
			s.add("clone", "latency snapshot → agent reachable < 3s", true, "%s", detail)
		case !r.IdmapMounts && len(shared) > 0 && pct(shared, 50) < 3*time.Second:
			s.warn("clone", "latency snapshot → agent reachable < 3s", "%s — isolated clones pay a full rootfs chown because idmapped mounts are unavailable on this host", detail)
		default:
			s.add("clone", "latency snapshot → agent reachable < 3s", false, "%s", detail)
		}
	}

	a, b := sandboxes["alice"], sandboxes["bob"]

	// -- Generalization ----------------------------------------------------------
	mid := func(n string) string { x, _ := r.Sh(n, "cat /etc/machine-id"); return strings.TrimSpace(x.Stdout) }
	sshfp := func(n string) string {
		x, _ := r.Sh(n, "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d' ' -f2")
		return strings.TrimSpace(x.Stdout)
	}
	dockerID := func(n string) string {
		x, _ := r.Sh(n, "cat /var/lib/docker/engine-id")
		return strings.TrimSpace(x.Stdout)
	}
	ta, tb, tt := mid(a), mid(b), strings.TrimSpace(tplMID.Stdout)
	s.add("generalize", "unique machine-id", ta != "" && tb != "" && ta != tb && ta != tt && tb != tt, "template %s… alice %s… bob %s…", short(tt), short(ta), short(tb))
	sa, sb, stp := sshfp(a), sshfp(b), strings.TrimSpace(tplSSH.Stdout)
	s.add("generalize", "unique SSH host keys", sa != "" && sa != sb && sa != stp, "template %s alice %s bob %s", short(stp), short(sa), short(sb))
	da, db, dt := dockerID(a), dockerID(b), strings.TrimSpace(tplDocker.Stdout)
	s.add("generalize", "unique Docker engine ID", da != "" && da != db && da != dt, "template %s… alice %s… bob %s…", short(dt), short(da), short(db))

	// -- Idmap isolation -----------------------------------------------------------
	ca, _ := r.Config(a)
	cb, _ := r.Config(b)
	ba, bb := ca["volatile.idmap.base"], cb["volatile.idmap.base"]
	s.add("isolation", "distinct host uid ranges (idmap.isolated)", ba != "" && ba != bb && ba != "0" && bb != "0", "alice base=%s bob base=%s", ba, bb)

	// "Container escape": a process running as alice's dev user on the host.
	aliceHostUID := atoi(ba) + vault.SandboxUID
	out, err := exec.Command("setpriv", "--reuid", strconv.Itoa(aliceHostUID), "--regid", strconv.Itoa(aliceHostUID), "--clear-groups",
		"cat", "/var/lib/twinbox/auth/bob/codex/auth.json", "/var/lib/twinbox/auth/alice/codex/auth.json").CombinedOutput()
	s.add("isolation", "escaped sandbox uid cannot read any vault", err != nil && !strings.Contains(string(out), "sk-fake"),
		"as host uid %d: %s", aliceHostUID, oneLine(string(out)))

	// -- Credential delivery -------------------------------------------------------------
	for _, u := range users {
		n := sandboxes[u]
		other := "bob"
		if u == "bob" {
			other = "alice"
		}
		x, _ := r.Exec(n, vault.SandboxUID, nil, "sh", "-c", "ls /opt/twinbox/auth; cat /opt/twinbox/auth/codex/auth.json; grep -rl "+other+" /opt/twinbox/auth || true")
		ok := strings.Contains(x.Stdout, "sk-fake-"+u) && !strings.Contains(x.Stdout, other) && strings.Contains(x.Stdout, "codex") && !strings.Contains(x.Stdout, "claude")
		s.add("credentials", u+" sees only own vault", ok, "%s", oneLine(x.Stdout+x.Stderr))
	}
	x, _ := r.Exec(a, vault.SandboxUID, nil, "sh", "-c", "echo refreshed > /opt/twinbox/auth/codex/refresh-probe && id -u")
	mode := "shift=true idmapped mount"
	if !r.IdmapMounts {
		n, err := r.WriteBack(a, "alice", creds())
		mode = fmt.Sprintf("copy_in_writeback, %d files pulled back, err=%v", n, err)
	}
	fi, statErr := os.Stat("/var/lib/twinbox/auth/alice/codex/refresh-probe")
	hostOwner := -1
	if statErr == nil {
		hostOwner = int(fileUID(fi))
	}
	s.add("credentials", "sandbox write-back lands in vault as unshifted uid", statErr == nil && hostOwner == vault.SandboxUID,
		"in-sandbox uid %s → host owner uid %d (%s)", strings.TrimSpace(x.Stdout), hostOwner, mode)

	// Same user, second sandbox shares the live vault (OAuth refreshes propagate).
	if r.Exists("alice-2") {
		_ = r.Delete("alice-2")
	}
	if _, err := r.Clone(ctx, incusrunner.CloneReq{Name: "alice-2", Snapshot: s.tpl + "/v1", Owner: "alice", Creds: creds()}); err == nil {
		y, _ := r.Exec("alice-2", vault.SandboxUID, nil, "cat", "/opt/twinbox/auth/codex/refresh-probe")
		s.add("credentials", "same-user sandboxes share refreshed credentials", strings.TrimSpace(y.Stdout) == "refreshed", "alice-2 reads %q", strings.TrimSpace(y.Stdout))
		_ = r.Delete("alice-2")
	}

	// -- CLI config-dir support ----------------------------------------------------------------
	if has, _ := r.Sh(a, "which codex gh claude | wc -l"); strings.TrimSpace(has.Stdout) == "3" {
		c1, _ := r.Exec(a, vault.SandboxUID, map[string]string{"CODEX_HOME": "/opt/twinbox/auth/codex"}, "codex", "login", "status")
		s.add("harness", "codex honours CODEX_HOME (dir_mount_rw)", strings.Contains(c1.Stdout+c1.Stderr, "API key configured"), "%s", oneLine(c1.Stdout+c1.Stderr))
		c2, _ := r.Exec(a, vault.SandboxUID, map[string]string{"GH_CONFIG_DIR": "/opt/twinbox/auth/gh"}, "gh", "auth", "status")
		s.add("harness", "gh honours GH_CONFIG_DIR", strings.Contains(c2.Stdout+c2.Stderr, "/opt/twinbox/auth/gh/hosts.yml"), "%s", oneLine(c2.Stdout+c2.Stderr))
		c3, _ := r.Exec(a, vault.SandboxUID, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-fake-alice"}, "claude", "auth", "status")
		s.add("harness", "claude accepts env_token (CLAUDE_CODE_OAUTH_TOKEN)", strings.Contains(c3.Stdout, `"loggedIn": true`), "%s", oneLine(c3.Stdout))
		c4, _ := r.Exec(a, vault.SandboxUID, map[string]string{"CLAUDE_CONFIG_DIR": "/home/dev/.twinbox-claude"}, "sh", "-c", "rm -rf /home/dev/.claude.json /home/dev/.claude; claude auth status >/dev/null 2>&1; ls -a /home/dev/.twinbox-claude; test -e /home/dev/.claude.json && echo HOME_CLAUDE_JSON_PRESENT || true")
		s.add("harness", "CLAUDE_CONFIG_DIR keeps .claude.json inside config dir", strings.Contains(c4.Stdout, ".claude.json") && !strings.Contains(c4.Stdout, "HOME_CLAUDE_JSON_PRESENT"), "%s", oneLine(c4.Stdout))
	} else {
		s.note("agent CLIs not installed in template; harness checks skipped (build with --with-clis)")
	}

	// -- Nested Docker compose, same ports, concurrently ----------------------------------------
	type composeRes struct {
		name string
		dur  time.Duration
		res  incusrunner.ExecResult
		err  error
	}
	ch := make(chan composeRes, 2)
	for _, n := range []string{a, b} {
		go func(n string) {
			t0 := time.Now()
			x, err := r.Sh(n, `cd /srv/app && docker compose up -d >/dev/null 2>&1 && for i in $(seq 1 60); do docker compose exec -T db pg_isready -q && break; sleep 0.5; done;
curl -s -o /dev/null -w "web=%{http_code} " localhost:3000; docker compose exec -T db psql -U postgres -tAc "SELECT v FROM seed"; docker info --format "storage={{.Driver}}"`)
			ch <- composeRes{n, time.Since(t0), x, err}
		}(n)
	}
	for i := 0; i < 2; i++ {
		c := <-ch
		ok := c.err == nil && strings.Contains(c.res.Stdout, "web=200") && strings.Contains(c.res.Stdout, "from-template")
		s.add("docker", c.name+" compose up on :3000/:5432 (concurrent)", ok, "%s in %s", oneLine(c.res.Stdout), ms(c.dur))
	}

	// -- Network isolation ---------------------------------------------------------------------
	ipB, _ := r.IPv4(b)
	hostLAN := firstNonBridge()
	probe := func(from, target string) incusrunner.ExecResult {
		x, _ := r.Sh(from, "curl -s -m 3 -o /dev/null -w '%{http_code}' "+target+" || echo BLOCKED")
		return x
	}
	baseline, _ := exec.Command("curl", "-s", "-m", "3", "-o", "/dev/null", "-w", "%{http_code}", "http://"+ipB+":3000").Output()
	s.add("network", "baseline: host reaches bob:3000", string(baseline) == "200", "http %s (proves the service is up)", baseline)
	for _, tc := range []struct{ name, target string }{
		{"alice → bob sandbox :3000", "http://" + ipB + ":3000"},
		{"alice → host sandbox-bridge gateway", "http://" + incusrunner.SandboxGateway + ":" + hostProbePort},
		{"alice → host template-bridge gateway", "http://10.77.0.1:" + hostProbePort},
		{"alice → host LAN address", "http://" + hostLAN + ":" + hostProbePort},
		{"alice → host Tailscale IP (simulated)", "http://" + simTailscaleIP + ":" + hostProbePort},
	} {
		x := probe(a, tc.target)
		s.add("network", tc.name+" blocked", strings.Contains(x.Stdout, "BLOCKED") || strings.HasPrefix(x.Stdout, "000"), "%s → %s", tc.target, oneLine(x.Stdout))
	}
	x, _ = r.Sh(a, "getent hosts deb.debian.org >/dev/null && echo dns-ok; curl -s -m 10 -o /dev/null -w '%{http_code}' https://deb.debian.org/")
	s.add("network", "alice → DNS + internet allowed", strings.Contains(x.Stdout, "dns-ok") && strings.HasSuffix(strings.TrimSpace(x.Stdout), "200"), "%s", oneLine(x.Stdout))

	// -- Limits ------------------------------------------------------------------------------------
	x, _ = r.Sh(a, "cat /sys/fs/cgroup/memory.max 2>/dev/null || cat /sys/fs/cgroup/memory/memory.limit_in_bytes")
	s.add("limits", "memory limit enforced via cgroup", strings.TrimSpace(x.Stdout) == "2147483648", "memory limit = %s", strings.TrimSpace(x.Stdout))
	x, _ = r.Sh(a, "fallocate -l 11G /var/tmp/big 2>&1; echo rc=$?; rm -f /var/tmp/big")
	s.add("limits", "10GiB root disk quota enforced", !strings.Contains(x.Stdout, "rc=0"), "fallocate 11G: %s", oneLine(x.Stdout))

	old := r.MinFreeFraction
	r.MinFreeFraction = 0.999
	_, err = r.Clone(ctx, incusrunner.CloneReq{Name: "headroom-probe", Snapshot: s.tpl + "/v1", Owner: "alice"})
	r.MinFreeFraction = old
	s.add("limits", "clone refused below storage headroom", err != nil && strings.Contains(err.Error(), "headroom") && !r.Exists("headroom-probe"), "%v", err)

	// -- Offboarding ----------------------------------------------------------------------------------
	if !keep {
		_ = r.Delete(b)
		delete(sandboxes, "bob")
		err = r.Vault.WipeUser("bob")
		_, statErr := os.Stat("/var/lib/twinbox/auth/bob")
		s.add("offboarding", "bob's sandboxes deleted + vault wiped", err == nil && os.IsNotExist(statErr) && !r.Exists(b), "vault gone=%v", os.IsNotExist(statErr))
	}
}

// ---------------------------------------------------------------------------
// host fixtures

func (s *spike) hostFixtures() func() {
	srv := &http.Server{Addr: "0.0.0.0:" + hostProbePort, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "host-probe")
	})}
	go func() { _ = srv.ListenAndServe() }()
	_ = exec.Command("ip", "link", "add", "twbx-ts0", "type", "dummy").Run()
	_ = exec.Command("ip", "addr", "add", simTailscaleIP+"/32", "dev", "twbx-ts0").Run()
	_ = exec.Command("ip", "link", "set", "twbx-ts0", "up").Run()
	s.note("simulated host Tailscale address %s on dummy interface twbx-ts0; host probe listener on :%s", simTailscaleIP, hostProbePort)
	return func() {
		_ = srv.Close()
		_ = exec.Command("ip", "link", "del", "twbx-ts0").Run()
	}
}

func hostAddrs() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.To4() == nil {
			continue
		}
		out = append(out, ipn.IP.String())
	}
	sort.Strings(out)
	return out
}

func firstNonBridge() string {
	for _, a := range hostAddrs() {
		if !strings.HasPrefix(a, "10.77.") && !strings.HasPrefix(a, "10.78.") && a != simTailscaleIP && !strings.HasPrefix(a, "172.17.") {
			return a
		}
	}
	return "127.0.0.1"
}

// ---------------------------------------------------------------------------
// helpers

func ms(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

func pct(ds []time.Duration, p int) time.Duration {
	c := append([]time.Duration(nil), ds...)
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	idx := (len(c) - 1) * p / 100
	return c[idx]
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 220 {
		s = s[:220] + "…"
	}
	return s
}

func fileUID(fi os.FileInfo) uint32 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid
	}
	return 0
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func (s *spike) markdown() string {
	var b strings.Builder
	b.WriteString("# Twinbox PoC — spike results\n\n")
	fmt.Fprintf(&b, "Generated by `twinbox-poc spike` on %s.\n\n", time.Now().UTC().Format(time.RFC3339))
	b.WriteString("| Area | Check | Result | Detail |\n| --- | --- | --- | --- |\n")
	for _, c := range s.checks {
		res := map[string]string{"PASS": "✅ PASS", "FAIL": "❌ FAIL", "WARN": "⚠️ WARN"}[c.Status]
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", c.Area, c.Name, res, strings.ReplaceAll(c.Detail, "|", "\\|"))
	}
	if len(s.notes) > 0 {
		b.WriteString("\n**Notes**\n\n")
		for _, n := range s.notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}
	return b.String()
}
