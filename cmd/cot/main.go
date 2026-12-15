// Command cot is the Cot CLI. It talks to cotd over its Unix
// socket; cotd identifies you by your Unix uid.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/tuanna-hsp/cot/internal/client"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

const usage = `cot: drive isolated, replicated dev environments

Usage: cot [--socket PATH] [--json] <command> ...

  whoami
  environment  create <name> [--image debian/12] [--agents claude,codex|none] [--runner NAME] | ls | show <name> | shell <name> [--user dev] [-- cmd...]
               egress <name> open | allowlist [host ...]
            agents <name> [--agents claude,codex|all] | lock <name> | unlock <name> [--force] | rm <name>
            maintainer add|rm <name> <user>
  snapshot  create <environment> [--label v3] [--notes ..] [--allow-path P --reason ..] | ls [environment]
            rm <environment>@<label>
  sandbox   clone <environment>[@label] [--name N] [--cpu 2] [--memory 4GiB] [--disk 20GiB] | ls
            show <name> | shell <name> [--root] [-- cmd...] | exec <name> [--root] -- <cmd...>
            start <name> | stop <name> | rm <name>
  auth      ls | login <harness> | set-token <harness> [--label L]  (token read from stdin) | rm <harness>
  harness   ls
  runner    ls | add <name> [--users alice,bob] | users <name> [alice,bob] | rm <name>
  user      add <id> [--role member|admin] [--unix-uid N] [--tailscale-login L] [--email E] [--git-name ..] [--git-email ..]
            ls | set-role <id> <role> | set-tailscale <id> [login] | set-email <id> [email] | rm <id>   (admin)
  audit     [--limit 50]   (admin)
`

type cli struct {
	c    *client.Client
	json bool
	ctx  context.Context
	out  io.Writer
}

func main() {
	gfs := flag.NewFlagSet("cot", flag.ContinueOnError)
	socket := gfs.String("socket", envOr("COT_SOCKET", client.DefaultSocket), "cotd socket")
	asJSON := gfs.Bool("json", false, "print JSON")
	devUser := gfs.String("dev-user", os.Getenv("COT_DEV_USER"), "act as this user (dev builds of cotd only)")
	gfs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	if err := gfs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	if gfs.NArg() == 0 {
		gfs.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := client.New(*socket)
	c.DevUser = *devUser
	app := &cli{c: c, json: *asJSON, ctx: ctx, out: os.Stdout}
	code, err := app.run(gfs.Args())
	if err != nil {
		var ae *client.Error
		var findings []any
		if errors.As(err, &ae) {
			findings, _ = ae.Body.Findings.([]any)
		}
		if len(findings) > 0 {
			fmt.Fprintln(os.Stderr, "error: credential scan blocked the snapshot:")
			for _, f := range findings {
				m, _ := f.(map[string]any)
				fmt.Fprintf(os.Stderr, "  %v  (%v)\n", m["path"], m["why"])
			}
			fmt.Fprintln(os.Stderr, "remove these files from the environment (or ask an admin to override with --allow-path ... --reason ...)")
		} else {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// parse parses flags interspersed with positional arguments. Everything after
// "--" is returned in rest.
func parse(fs *flag.FlagSet, args []string) (pos, rest []string, err error) {
	for i, a := range args {
		if a == "--" {
			rest = args[i+1:]
			args = args[:i]
			break
		}
	}
	fs.SetOutput(io.Discard)
	for {
		if err := fs.Parse(args); err != nil {
			return nil, nil, err
		}
		if fs.NArg() == 0 {
			return pos, rest, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func need(pos []string, n int, what string) error {
	if len(pos) != n {
		return fmt.Errorf("usage: %s", what)
	}
	return nil
}

func (a *cli) print(v any, table func(w *tabwriter.Writer)) error {
	if a.json || table == nil {
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	w := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
	table(w)
	return w.Flush()
}

func (a *cli) do(method, path string, in, out any) error { return a.c.Do(a.ctx, method, path, in, out) }

func (a *cli) run(args []string) (int, error) {
	group, args := args[0], args[1:]
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch group {
	case "whoami":
		var u store.User
		if err := a.do("GET", "/api/v1/whoami", nil, &u); err != nil {
			return 1, err
		}
		return 0, a.print(u, func(w *tabwriter.Writer) { fmt.Fprintf(w, "%s\t%s\n", u.ID, u.Role) })
	case "environment", "environments", "env":
		return 0, a.environment(sub, args)
	case "snapshot", "snapshots", "snap":
		return 0, a.snapshot(sub, args)
	case "sandbox", "sandboxes", "sbx":
		return a.sandbox(sub, args)
	case "auth":
		return 0, a.auth(sub, args)
	case "harness", "harnesses":
		var hs []map[string]any
		if err := a.do("GET", "/api/v1/harnesses", nil, &hs); err != nil {
			return 1, err
		}
		return 0, a.print(hs, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "ID\tNAME\tSTRATEGY")
			for _, h := range hs {
				fmt.Fprintf(w, "%v\t%v\t%v\n", h["id"], h["display_name"], h["strategy"])
			}
		})
	case "runner", "runners":
		return 0, a.runner(sub, args)
	case "user", "users":
		return 0, a.user(sub, args)
	case "audit":
		fs := flag.NewFlagSet("audit", flag.ContinueOnError)
		limit := fs.Int("limit", 50, "")
		if sub != "" {
			args = append([]string{sub}, args...)
		}
		if _, _, err := parse(fs, args); err != nil {
			return 2, err
		}
		var evs []store.AuditEvent
		if err := a.do("GET", "/api/v1/audit?limit="+strconv.Itoa(*limit), nil, &evs); err != nil {
			return 1, err
		}
		return 0, a.print(evs, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "TIME\tACTOR\tACTION\tRESOURCE\tDETAILS")
			for _, e := range evs {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s:%s\t%s\n", e.TS[:19], e.ActorUserID, e.Action, e.ResourceType, e.ResourceID, e.DetailsJSON)
			}
		})
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return 0, nil
	}
	return 2, fmt.Errorf("unknown command %q (see cot help)", group)
}

// ---------------------------------------------------------------------------

func printEnvironments(a *cli, ts []store.Environment) error {
	return a.print(ts, func(w *tabwriter.Writer) {
		fmt.Fprintln(w, "NAME\tSTATUS\tIMAGE\tMAINTAINERS\tLOCKED BY")
		for _, t := range ts {
			status := t.Status
			if status == store.EnvironmentRunning || status == store.EnvironmentStopped {
				status = "ready" // Cot starts and stops it as needed
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.Name, status, t.Image, strings.Join(t.Maintainers, ","), t.LockHolder)
		}
	})
}

// agentList reads --agents; nil leaves the choice to the server.
func agentList(v string) []string {
	switch v {
	case "", "all":
		return nil
	case "none":
		return []string{}
	}
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
}

func (a *cli) environment(sub string, args []string) error {
	fs := flag.NewFlagSet("environment", flag.ContinueOnError)
	image := fs.String("image", "debian/12", "base image alias")
	force := fs.Bool("force", false, "break another user's lock (admin)")
	user := fs.String("user", "root", "shell user: root or dev")
	agents := fs.String("agents", "", "agents to install: a list such as claude,codex, or all or none")
	onRunner := fs.String("runner", "", "make it on this remote runner (default: this machine)")
	pos, rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	base := "/api/v1/environments"
	var t store.Environment
	one := func(err error) error {
		if err != nil {
			return err
		}
		return printEnvironments(a, []store.Environment{t})
	}
	switch sub {
	case "create":
		if err := need(pos, 1, "cot environment create <name> [--image debian/12] [--agents claude,codex|none] [--runner NAME]"); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "creating environment %s from %s (first use downloads the image)...\n", pos[0], *image)
		return one(a.do("POST", base, service.CreateEnvironmentReq{Name: pos[0], Image: *image, Agents: agentList(*agents), Runner: *onRunner}, &t))
	case "ls", "list", "":
		var ts []store.Environment
		if err := a.do("GET", base, nil, &ts); err != nil {
			return err
		}
		return printEnvironments(a, ts)
	case "show":
		if err := need(pos, 1, "cot environment show <name>"); err != nil {
			return err
		}
		if err := a.do("GET", base+"/"+pos[0], nil, &t); err != nil {
			return err
		}
		return a.print(t, nil)
	case "lock":
		if err := need(pos, 1, "cot environment lock <name>"); err != nil {
			return err
		}
		return one(a.do("POST", base+"/"+pos[0]+"/lock", nil, &t))
	case "agents":
		if err := need(pos, 1, "cot environment agents <name> [--agents claude,codex|all]"); err != nil {
			return err
		}
		// Without --agents: the current versions of those that are there.
		req := service.InstallAgentsReq{Agents: agentList(*agents)}
		if *agents == "all" {
			var hs []harness.Harness
			if err := a.do("GET", "/api/v1/harnesses", nil, &hs); err != nil {
				return err
			}
			req.Agents = []string{}
			for _, h := range hs {
				if h.Installable() {
					req.Agents = append(req.Agents, h.ID)
				}
			}
		}
		fmt.Fprintf(os.Stderr, "installing the agents in %s (you hold its edit lock; `cot snapshot create %s` releases it and gives them to new sessions)\n", pos[0], pos[0])
		return one(a.do("POST", base+"/"+pos[0]+"/agents", req, &t))
	case "unlock":
		if err := need(pos, 1, "cot environment unlock <name> [--force]"); err != nil {
			return err
		}
		return one(a.do("POST", base+"/"+pos[0]+"/unlock?force="+strconv.FormatBool(*force), nil, &t))
	case "rm", "delete":
		if err := need(pos, 1, "cot environment rm <name>"); err != nil {
			return err
		}
		return a.do("DELETE", base+"/"+pos[0], nil, nil)
	case "egress":
		if len(pos) < 2 || (pos[1] != store.EgressOpen && pos[1] != store.EgressAllowlist) {
			return errors.New("usage: cot environment egress <environment> open | allowlist [host ...]")
		}
		return one(a.do("PUT", base+"/"+pos[0]+"/egress", service.EgressReq{Mode: pos[1], Allow: append([]string{}, pos[2:]...)}, &t))
	case "maintainer", "maintainers":
		if len(pos) != 3 || (pos[0] != "add" && pos[0] != "rm") {
			return errors.New("usage: cot environment maintainer add|rm <environment> <user>")
		}
		m := "PUT"
		if pos[0] == "rm" {
			m = "DELETE"
		}
		return one(a.do(m, base+"/"+pos[1]+"/maintainers/"+pos[2], nil, &t))
	case "shell":
		if err := need(pos, 1, "cot environment shell <name> [--user dev]"); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "editing environment %s (you hold its edit lock; `cot snapshot create %s` releases it)\n", pos[0], pos[0])
		_, err := a.shell(base+"/"+pos[0]+"/shell", *user != "dev", rest)
		return err
	}
	return fmt.Errorf("unknown environment command %q", sub)
}

func (a *cli) snapshot(sub string, args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	label := fs.String("label", "", "snapshot label (default v<N>)")
	notes := fs.String("notes", "", "notes")
	reason := fs.String("reason", "", "justification for --allow-path (admin)")
	var allow multiFlag
	fs.Var(&allow, "allow-path", "override a credential-scan finding (admin, repeatable)")
	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	switch sub {
	case "create", "take":
		if err := need(pos, 1, "cot snapshot create <environment> [--label L]"); err != nil {
			return err
		}
		var sn store.Snapshot
		if err := a.do("POST", "/api/v1/snapshots", service.CreateSnapshotReq{Environment: pos[0], Label: *label, Notes: *notes, AllowPaths: allow, Reason: *reason}, &sn); err != nil {
			return err
		}
		return a.print(sn, func(w *tabwriter.Writer) {
			fmt.Fprintf(w, "snapshot %s@%s created (credential scan passed; edit lock released)\n", sn.EnvironmentName, sn.Label)
		})
	case "ls", "list", "":
		q := ""
		if len(pos) == 1 {
			q = "?environment=" + url.QueryEscape(pos[0])
		}
		var ss []store.Snapshot
		if err := a.do("GET", "/api/v1/snapshots"+q, nil, &ss); err != nil {
			return err
		}
		return a.print(ss, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "SNAPSHOT\tCREATED BY\tCREATED\tNOTES")
			for _, s := range ss {
				fmt.Fprintf(w, "%s@%s\t%s\t%s\t%s\n", s.EnvironmentName, s.Label, s.CreatedByUserID, s.CreatedAt[:19], s.Notes)
			}
		})
	case "rm", "delete":
		if len(pos) != 1 || !strings.Contains(pos[0], "@") {
			return errors.New("usage: cot snapshot rm <environment>@<label>")
		}
		env, l, _ := strings.Cut(pos[0], "@")
		return a.do("DELETE", "/api/v1/snapshots/"+env+"/"+l, nil, nil)
	}
	return fmt.Errorf("unknown snapshot command %q", sub)
}

func printSandboxes(a *cli, xs []store.Sandbox) error {
	return a.print(xs, func(w *tabwriter.Writer) {
		fmt.Fprintln(w, "NAME\tSTATUS\tSNAPSHOT\tINSTANCE\tERROR")
		for _, x := range xs {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", x.Name, x.Status, x.Snapshot, x.DriverRef, x.Error)
		}
	})
}

func (a *cli) sandbox(sub string, args []string) (int, error) {
	fs := flag.NewFlagSet("sandbox", flag.ContinueOnError)
	name := fs.String("name", "", "sandbox name")
	cpu := fs.String("cpu", "", "CPU limit")
	mem := fs.String("memory", "", "memory limit")
	disk := fs.String("disk", "", "disk quota")
	root := fs.Bool("root", false, "run as root instead of dev")
	pos, rest, err := parse(fs, args)
	if err != nil {
		return 2, err
	}
	base := "/api/v1/sandboxes"
	var x store.Sandbox
	one := func(err error) (int, error) {
		if err != nil {
			return 1, err
		}
		return 0, printSandboxes(a, []store.Sandbox{x})
	}
	switch sub {
	case "clone", "new", "create":
		if err := need(pos, 1, "cot sandbox clone <environment>[@label] [--name N]"); err != nil {
			return 2, err
		}
		env, label, _ := strings.Cut(pos[0], "@")
		return one(a.do("POST", base, service.CloneReq{Name: *name, Environment: env, Label: label,
			Limits: runner.Limits{CPU: *cpu, Memory: *mem, DiskSize: *disk}}, &x))
	case "ls", "list", "":
		var xs []store.Sandbox
		if err := a.do("GET", base, nil, &xs); err != nil {
			return 1, err
		}
		return 0, printSandboxes(a, xs)
	case "show":
		if err := need(pos, 1, "cot sandbox show <name>"); err != nil {
			return 2, err
		}
		if err := a.do("GET", base+"/"+pos[0], nil, &x); err != nil {
			return 1, err
		}
		return 0, a.print(x, nil)
	case "start", "stop":
		if err := need(pos, 1, "cot sandbox "+sub+" <name>"); err != nil {
			return 2, err
		}
		return one(a.do("POST", base+"/"+pos[0]+"/"+sub, nil, &x))
	case "rm", "delete", "destroy":
		if err := need(pos, 1, "cot sandbox rm <name>"); err != nil {
			return 2, err
		}
		return 0, a.do("DELETE", base+"/"+pos[0], nil, nil)
	case "exec":
		if len(pos) != 1 || len(rest) == 0 {
			return 2, errors.New("usage: cot sandbox exec <name> [--root] -- <cmd...>")
		}
		var res runner.ExecResult
		if err := a.do("POST", base+"/"+pos[0]+"/exec", service.ExecReq{Command: rest, Root: *root}, &res); err != nil {
			return 1, err
		}
		if a.json {
			return res.Exit, a.print(res, nil)
		}
		fmt.Fprint(os.Stdout, res.Stdout)
		fmt.Fprint(os.Stderr, res.Stderr)
		return res.Exit, nil
	case "shell":
		if err := need(pos, 1, "cot sandbox shell <name> [--root]"); err != nil {
			return 2, err
		}
		return a.shell(base+"/"+pos[0]+"/shell", *root, rest)
	}
	return 2, fmt.Errorf("unknown sandbox command %q", sub)
}

func (a *cli) auth(sub string, args []string) error {
	fs := flag.NewFlagSet("auth", flag.ContinueOnError)
	label := fs.String("label", "", "account label, e.g. your email")
	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	switch sub {
	case "ls", "list", "status", "":
		var st []service.AuthStatus
		if err := a.do("GET", "/api/v1/auth", nil, &st); err != nil {
			return err
		}
		return a.print(st, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "HARNESS\tSTRATEGY\tSTATUS\tACCOUNT\tHOW TO CONNECT")
			for _, s := range st {
				status, acct := "-", ""
				if s.Connection != nil {
					status, acct = s.Connection.Status, s.Connection.AccountLabel
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.ID, s.Strategy, status, acct, s.LoginHint)
			}
		})
	case "login":
		if err := need(pos, 1, "cot auth login <harness>"); err != nil {
			return err
		}
		if _, err := a.shell("/api/v1/auth/"+url.PathEscape(pos[0])+"/login", false, nil); err != nil {
			return err
		}
		return nil
	case "set-token":
		if err := need(pos, 1, "cot auth set-token <harness> [--label L] < token"); err != nil {
			return err
		}
		var tok []byte
		if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintf(os.Stderr, "paste the %s token (input hidden): ", pos[0])
			tok, err = term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
		} else {
			tok, err = io.ReadAll(io.LimitReader(os.Stdin, 16384))
		}
		if err != nil {
			return err
		}
		var c store.AuthConnection
		if err := a.do("PUT", "/api/v1/auth/"+pos[0]+"/token", map[string]string{"token": string(tok), "label": *label}, &c); err != nil {
			return err
		}
		return a.print(c, func(w *tabwriter.Writer) { fmt.Fprintf(w, "%s credentials saved to your vault\n", c.HarnessID) })
	case "rm", "logout":
		if err := need(pos, 1, "cot auth rm <harness>"); err != nil {
			return err
		}
		return a.do("DELETE", "/api/v1/auth/"+pos[0], nil, nil)
	}
	return fmt.Errorf("unknown auth command %q", sub)
}

func (a *cli) runner(sub string, args []string) error {
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	users := fs.String("users", "", "who may use it, comma-separated (default: everyone)")
	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	list := func(v string) []string {
		return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	base := "/api/v1/runners"
	switch sub {
	case "", "ls", "list":
		var rs []store.Runner
		if err := a.do("GET", base, nil, &rs); err != nil {
			return err
		}
		return a.print(rs, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "NAME\tMODE\tOS/ARCH\tSTATUS\tADDRESS\tUSERS")
			for _, r := range rs {
				who := strings.Join(r.Users, ",")
				if who == "" {
					who = "everyone"
				}
				fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%s\t%s\n", r.Name, r.Mode, r.OS, r.Arch, r.Status, r.Addr, who)
			}
		})
	case "add":
		if err := need(pos, 1, "cot runner add <name> [--users alice,bob]"); err != nil {
			return err
		}
		var inv service.RunnerInvite
		if err := a.do("POST", base, service.AddRunnerReq{Name: pos[0], Users: list(*users)}, &inv); err != nil {
			return err
		}
		if a.json {
			return a.print(inv, nil)
		}
		fmt.Fprintf(a.out, "On the new machine, within an hour, as root:\n\n  cot-runner join --server <this cotd's URL> --token %s --listen <its tailscale ip>:7790\n  systemctl enable --now cot-runner\n", inv.Token)
		return nil
	case "users":
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("usage: cot runner users <name> [alice,bob] (none: everyone)")
		}
		var who []string
		if len(pos) == 2 {
			who = list(pos[1])
		}
		var r store.Runner
		if err := a.do("PUT", base+"/"+pos[0]+"/users", map[string][]string{"users": who}, &r); err != nil {
			return err
		}
		return a.print(r, nil)
	case "rm", "remove":
		if err := need(pos, 1, "cot runner rm <name>"); err != nil {
			return err
		}
		return a.do("DELETE", base+"/"+pos[0], nil, nil)
	}
	return fmt.Errorf("unknown runner command %q", sub)
}

func (a *cli) user(sub string, args []string) error {
	fs := flag.NewFlagSet("user", flag.ContinueOnError)
	role := fs.String("role", "member", "admin or member")
	uid := fs.Int("unix-uid", -1, "local Unix uid that authenticates as this user")
	login := fs.String("tailscale-login", "", "Tailscale login name")
	email := fs.String("email", "", "Google account email for signing in outside the tailnet")
	gitName := fs.String("git-name", "", "Git author name")
	gitEmail := fs.String("git-email", "", "Git author email")
	maxRun := fs.Int("max-running", 0, "running sandbox cap (0: default)")
	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}
	printUsers := func(us []store.User) error {
		return a.print(us, func(w *tabwriter.Writer) {
			fmt.Fprintln(w, "ID\tROLE\tSTATUS\tUNIX UID\tTAILSCALE\tSIGN-IN EMAIL\tMAX RUNNING")
			for _, u := range us {
				uidS := "-"
				if u.UnixUID != nil {
					uidS = strconv.Itoa(*u.UnixUID)
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n", u.ID, u.Role, u.Status, uidS, u.TailscaleLogin, u.SignInEmail, u.MaxRunningSandboxes)
			}
		})
	}
	switch sub {
	case "add":
		if err := need(pos, 1, "cot user add <id> [--unix-uid N] [--role member]"); err != nil {
			return err
		}
		req := service.AddUserReq{ID: pos[0], Role: *role, TailscaleLogin: *login, SignInEmail: *email, GitName: *gitName, GitEmail: *gitEmail, MaxRunning: *maxRun}
		if *uid >= 0 {
			req.UnixUID = uid
		}
		var u store.User
		if err := a.do("POST", "/api/v1/users", req, &u); err != nil {
			return err
		}
		return printUsers([]store.User{u})
	case "ls", "list", "":
		var us []store.User
		if err := a.do("GET", "/api/v1/users", nil, &us); err != nil {
			return err
		}
		return printUsers(us)
	case "set-role":
		if err := need(pos, 2, "cot user set-role <id> admin|member"); err != nil {
			return err
		}
		var u store.User
		if err := a.do("PUT", "/api/v1/users/"+pos[0]+"/role", map[string]string{"role": pos[1]}, &u); err != nil {
			return err
		}
		return printUsers([]store.User{u})
	case "set-tailscale":
		if len(pos) == 1 {
			pos = append(pos, "")
		}
		if err := need(pos, 2, "cot user set-tailscale <id> [login] (without a login: remove it)"); err != nil {
			return err
		}
		var u store.User
		if err := a.do("PUT", "/api/v1/users/"+pos[0]+"/tailscale", map[string]string{"login": pos[1]}, &u); err != nil {
			return err
		}
		return printUsers([]store.User{u})
	case "set-email":
		if len(pos) == 1 {
			pos = append(pos, "")
		}
		if err := need(pos, 2, "cot user set-email <id> [email] (without an email: remove it)"); err != nil {
			return err
		}
		var u store.User
		if err := a.do("PUT", "/api/v1/users/"+pos[0]+"/signin-email", map[string]string{"email": pos[1]}, &u); err != nil {
			return err
		}
		return printUsers([]store.User{u})
	case "rm", "remove", "offboard":
		if err := need(pos, 1, "cot user rm <id>"); err != nil {
			return err
		}
		var res service.OffboardResult
		if err := a.do("DELETE", "/api/v1/users/"+pos[0], nil, &res); err != nil {
			return err
		}
		return a.print(res, func(w *tabwriter.Writer) {
			fmt.Fprintf(w, "offboarded %s: access revoked, credentials detached and wiped, %d sandbox(es) destroyed\n", res.User, len(res.SandboxesDestroyed))
			for _, e := range res.Errors {
				fmt.Fprintf(w, "  warning: %s\n", e)
			}
		})
	}
	return fmt.Errorf("unknown user command %q", sub)
}

// shell attaches the terminal to a remote PTY.
func (a *cli) shell(path string, root bool, cmd []string) (int, error) {
	q := url.Values{}
	if root {
		q.Set("root", "true")
	}
	fd := int(os.Stdin.Fd())
	if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		q.Set("w", strconv.Itoa(w))
		q.Set("h", strconv.Itoa(h))
	}
	for _, c := range cmd {
		q.Add("cmd", c)
	}
	conn, br, err := a.c.Attach(a.ctx, path, q)
	if err != nil {
		return 1, err
	}
	defer conn.Close()
	if term.IsTerminal(fd) {
		old, err := term.MakeRaw(fd)
		if err == nil {
			defer term.Restore(fd, old)
		}
	}
	go func() { _, _ = io.Copy(conn, os.Stdin) }()
	_, _ = io.Copy(os.Stdout, br)
	return 0, nil
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
