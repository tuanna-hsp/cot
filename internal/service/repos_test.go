package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sugetek/cot/internal/proto"
	"github.com/sugetek/cot/internal/runner"
	"github.com/sugetek/cot/internal/store"
)

// gitEnvironment runs the service's scripts for real in a temporary home
// directory, where github.com is a directory of bare repositories.
type gitEnvironment struct {
	*env
	t    *testing.T
	home string
	hub  string // <hub>/acme/app.git
	mu   sync.Mutex
	prs  []map[string]any
}

func newGitEnv(t *testing.T) *gitEnvironment {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	g := &gitEnvironment{env: setup(t), t: t, home: t.TempDir(), hub: t.TempDir()}
	g.echoHarness(t)
	g.template(t, g.alice, "myapp")
	t.Cleanup(g.svc.Shutdown)
	_ = os.WriteFile(filepath.Join(g.home, ".gitconfig"), []byte("[url \""+g.hub+"/\"]\n\tinsteadOf = https://github.com/\n[protocol \"file\"]\n\tallow = always\n"), 0o600)
	g.sh(`mkdir -p acme other seed
for r in acme/app acme/web other/app; do git init -q --bare -b main $r.git; done
git init -q -b main seed; cd seed; printf '1\n2\n3\n' >a.txt; git add .; git commit -qm first
for r in acme/app acme/web other/app; do git push -q ../$r.git main; done
git switch -qc dev; echo dev >dev.txt; git add .; git commit -qm dev; git push -q ../acme/app.git dev`, g.hub)

	g.fr.ExecHook = func(_ string, req runner.ExecReq) (runner.ExecResult, error) {
		c := exec.Command(req.Command[0], req.Command[1:]...)
		c.Dir = g.home
		for i, a := range c.Args {
			c.Args[i] = strings.ReplaceAll(a, "/home/dev", g.home)
		}
		c.Env = g.environ()
		for k, v := range req.Env {
			c.Env = append(c.Env, k+"="+v)
		}
		var out, stderr bytes.Buffer
		c.Stdout, c.Stderr = &out, &stderr
		err := c.Run()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			return runner.ExecResult{}, err
		}
		return runner.ExecResult{Stdout: strings.ReplaceAll(out.String(), g.home, "/home/dev"), Stderr: stderr.String(), Exit: c.ProcessState.ExitCode()}, nil
	}

	g.alice.GitName, g.alice.GitEmail = "", "" // looked up on GitHub
	if err := g.svc.Store.UpdateUser(context.Background(), g.alice); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(g.github))
	t.Cleanup(api.Close)
	g.svc.GitHub.BaseURL = api.URL
	if _, err := g.svc.SetToken(context.Background(), g.alice, "gh", "github_pat_secret", ""); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g *gitEnvironment) environ() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + g.home, "GIT_CONFIG_NOSYSTEM=1"}
}

func (g *gitEnvironment) sh(script string, dir ...string) string {
	g.t.Helper()
	c := exec.Command("sh", "-ec", script)
	c.Dir = filepath.Join(append([]string{g.home}, dir...)...)
	if len(dir) > 0 && filepath.IsAbs(dir[0]) {
		c.Dir = filepath.Join(dir...)
	}
	c.Env = append(g.environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		g.t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func (g *gitEnvironment) github(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer github_pat_secret" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var out any
	switch r.Method + " " + r.URL.Path {
	case "GET /user":
		out = map[string]any{"id": 7, "login": "octo", "name": "Octo Cat"}
	case "GET /user/repos":
		out = []map[string]any{{"full_name": "acme/app", "default_branch": "main"}, {"full_name": "acme/old", "archived": true}}
	case "GET /repos/acme/app/branches":
		out = []map[string]any{{"name": "main"}, {"name": "dev"}}
	case "GET /repos/acme/app/pulls":
		out = g.prs
		if len(g.prs) == 0 {
			out = []any{}
		}
	case "POST /repos/acme/app/pulls":
		b, _ := io.ReadAll(r.Body)
		var in map[string]any
		_ = json.Unmarshal(b, &in)
		pr := map[string]any{"number": 12, "html_url": "https://github.com/acme/app/pull/12", "title": in["title"], "state": "open", "draft": in["draft"], "in": in}
		g.prs = append(g.prs, pr)
		out = pr
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (g *gitEnvironment) start(req StartSessionReq) *store.Session {
	g.t.Helper()
	req.Template, req.Harness = "myapp", "echo"
	s, err := g.svc.StartSession(context.Background(), g.alice, req)
	if err != nil {
		g.t.Fatal(err)
	}
	return s
}

func (g *gitEnvironment) changes(id, scope string) Changes {
	g.t.Helper()
	c, err := g.svc.SessionChanges(context.Background(), g.alice, id, scope)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, r := range c.Repos {
		if r.Error != "" {
			g.t.Fatalf("%s: %s", r.Path, r.Error)
		}
	}
	return c
}

func TestPickedReposToPullRequest(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	s := g.start(StartSessionReq{Title: "Fix the Login!", Repos: []RepoPick{
		{Repo: "acme/app", Branch: "dev"}, {Repo: "https://github.com/acme/web"}, {Repo: "other/app"}}})
	s = waitStatus(t, g.env, s.ID, store.SessionIdle)
	if s.Cwd != "/home/dev/app" || !strings.HasPrefix(s.Branch, "cot/fix-the-login-") {
		t.Fatalf("session: %+v", s)
	}
	// Two repositories named app do not collide, and each is on the work branch.
	for _, d := range []string{"app", "web", "other-app"} {
		if b := g.sh(`git branch --show-current`, d); b != s.Branch {
			t.Fatalf("%s is on %q", d, b)
		}
	}
	if g.sh(`cat dev.txt`, "app") != "dev" {
		t.Fatal("base branch was ignored")
	}
	c := g.changes(s.ID, "")
	if len(c.Repos) != 3 || c.Files != 0 || c.Repos[0].GitHub != "acme/app" || c.Repos[0].Base != "dev" || c.Repos[0].OnBase {
		t.Fatalf("fresh session: %+v", c)
	}

	// Edits, deletions and untracked files are all in the diff.
	g.sh(`printf '1\n2 changed\n3\n' >a.txt; rm dev.txt; mkdir sub; printf 'x\ny\n' >'sub/new file.txt'`, "app")
	before := g.sh(`git status --porcelain`, "app")
	c = g.changes(s.ID, "all")
	r := c.Repos[0]
	if r.Files != 3 || r.Additions != 3 || r.Deletions != 2 || r.Uncommitted != 3 || r.Ahead != 0 {
		t.Fatalf("changes: %+v", r)
	}
	for _, want := range []string{"+2 changed", "deleted file mode", "+++ b/sub/new file.txt", "+y"} {
		if !strings.Contains(r.Patch, want) {
			t.Fatalf("patch lacks %q:\n%s", want, r.Patch)
		}
	}
	if after := g.sh(`git status --porcelain`, "app"); after != before {
		t.Fatalf("looking at changes touched the index:\n%s\n%s", before, after)
	}

	pr := GitReq{Path: "/home/dev/app", Title: "Fix login", Body: "Because."}
	if _, err := g.svc.CreatePR(ctx, g.alice, s.ID, pr); !errors.Is(err, ErrInvalid) {
		t.Fatalf("pull request with uncommitted work: %v", err)
	}
	if err := g.svc.Commit(ctx, g.alice, s.ID, GitReq{Path: "/home/dev/app", Message: "it's \"$(fixed)\""}); err != nil {
		t.Fatal(err)
	}
	if got := g.sh(`git log -1 --format='%s|%an|%ae'`, "app"); got != `it's "$(fixed)"|Octo Cat|7+octo@users.noreply.github.com` {
		t.Fatalf("commit: %s", got)
	}
	if err := g.svc.Commit(ctx, g.alice, s.ID, GitReq{Path: "/home/dev/app", Message: "again"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty commit: %v", err)
	}
	if u := g.changes(s.ID, "uncommitted"); u.Files != 0 {
		t.Fatalf("uncommitted after commit: %+v", u)
	}
	if c = g.changes(s.ID, "all"); c.Files != 3 || c.Repos[0].Ahead != 1 || c.Repos[0].Unpushed != 1 || c.Repos[0].Pushed {
		t.Fatalf("after commit: %+v", c.Repos[0])
	}

	got, err := g.svc.CreatePR(ctx, g.alice, s.ID, pr)
	if err != nil || got.Number != 12 {
		t.Fatalf("pull request: %+v %v", got, err)
	}
	in := g.prs[0]["in"].(map[string]any)
	if in["head"] != s.Branch || in["base"] != "dev" || in["title"] != "Fix login" {
		t.Fatalf("pull request: %v", in)
	}
	if g.sh(`git rev-parse refs/heads/`+s.Branch, g.hub, "acme/app.git") == "" {
		t.Fatal("not pushed")
	}
	if c = g.changes(s.ID, "all"); c.Repos[0].PR == nil || c.Repos[0].PR.State != "open" || c.Repos[0].Unpushed != 0 {
		t.Fatalf("after pull request: %+v", c.Repos[0])
	}
	// Asking again returns the open one.
	if _, err := g.svc.CreatePR(ctx, g.alice, s.ID, pr); err != nil || len(g.prs) != 1 {
		t.Fatalf("second pull request: %v, %d", err, len(g.prs))
	}

	// Work on the base branch is moved off it.
	g.sh(`git switch -q main; git branch -qD `+s.Branch+`; echo z >z`, "web")
	if err := g.svc.Commit(ctx, g.alice, s.ID, GitReq{Path: "/home/dev/web", Message: "z"}); err != nil {
		t.Fatal(err)
	}
	if b := g.sh(`git branch --show-current`, "web"); b != s.Branch {
		t.Fatalf("committed on %s", b)
	}
	if err := g.svc.Push(ctx, g.alice, s.ID, GitReq{Path: "/home/dev/web"}); err != nil {
		t.Fatal(err)
	}

	if err := g.svc.Commit(ctx, g.alice, s.ID, GitReq{Path: "/etc", Message: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign path: %v", err)
	}
	for name, err := range map[string]error{
		"changes": func() error { _, err := g.svc.SessionChanges(ctx, g.bob, s.ID, ""); return err }(),
		"files":   func() error { _, err := g.svc.SessionFiles(ctx, g.bob, s.ID); return err }(),
		"commit":  g.svc.Commit(ctx, g.bob, s.ID, GitReq{Path: "/home/dev/app", Message: "x"}),
		"push":    g.svc.Push(ctx, g.bob, s.ID, GitReq{Path: "/home/dev/app"}),
		"config":  g.svc.SetConfig(ctx, g.bob, s.ID, proto.ConfigReq{ID: "model", Value: "large"}),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("bob: %s: %v", name, err)
		}
	}
	files, err := g.svc.SessionFiles(ctx, g.alice, s.ID)
	if err != nil || !strings.Contains(strings.Join(files, "\n")+"\n", "sub/new file.txt\n/home/dev/web/") {
		t.Fatalf("files: %v %v", files, err)
	}
}

func TestEnvironmentReposAreReused(t *testing.T) {
	g := newGitEnv(t)
	// The environment has acme/app with an ssh remote and a local commit, and a
	// repository without a remote.
	g.sh(`git clone -q ` + g.hub + `/acme/app.git work; cd work; git remote set-url origin https://github.com/acme/app.git; git remote set-head origin main
echo old >old; git add .; git commit -qm "in the template"
cd ..; git init -q -b main notes; cd notes; echo n >n; git add .; git commit -qm n`)
	s := g.start(StartSessionReq{Repos: []RepoPick{{Repo: "acme/app"}}})
	s = waitStatus(t, g.env, s.ID, store.SessionIdle)
	if s.Cwd != "/home/dev/work" {
		t.Fatalf("cloned again: %s", s.Cwd)
	}
	if c := g.changes(s.ID, ""); c.Files != 0 || len(c.Repos) != 2 {
		t.Fatalf("the environment's own commits count as changes: %+v", c)
	}
	g.sh(`echo m >>n`, "notes")
	// Repositories made during the session show up too.
	g.sh(`git clone -q ` + g.hub + `/acme/web.git later; echo l >later/l`)
	c := g.changes(s.ID, "")
	if len(c.Repos) != 3 || c.Files != 2 || c.Repos[2].Base != "main" || c.Repos[2].Additions != 1 {
		t.Fatalf("changes: %+v", c)
	}
	if err := g.svc.Push(context.Background(), g.alice, s.ID, GitReq{Path: "/home/dev/notes"}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no remote") {
		t.Fatalf("push without a remote: %v", err)
	}
}

func TestFailedSetupCanBeRetried(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	s := g.start(StartSessionReq{Prompt: "hello", Repos: []RepoPick{{Repo: "acme/app"}, {Repo: "acme/missing"}}})
	s = waitStatus(t, g.env, s.ID, store.SessionEnded)
	if len(s.Queue) != 1 || s.Queue[0].Text != "hello" {
		t.Fatalf("first message lost: %+v", s)
	}
	evs, _ := g.svc.Store.ListSessionEvents(ctx, s.ID, 0, 0)
	if last := string(evs[len(evs)-1].Payload); !strings.Contains(last, "acme/missing") || strings.Contains(last, "secret") {
		t.Fatalf("notice: %s", last)
	}
	g.sh(`git init -q --bare -b main acme/missing.git`, g.hub) // empty repository
	if err := g.svc.SendQueued(ctx, g.alice, s.ID, s.Queue[0].ID); err != nil {
		t.Fatal(err)
	}
	s = waitStatus(t, g.env, s.ID, store.SessionWaiting)
	if len(s.Queue) != 0 || s.Cwd != "/home/dev/app" || g.sh(`git branch --show-current`, "missing") != s.Branch {
		t.Fatalf("retried: %+v", s)
	}
}

func TestStopDuringSetup(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	hook := e.fr.ExecHook
	entered, release := make(chan struct{}), make(chan struct{})
	e.fr.ExecHook = func(ref string, req runner.ExecReq) (runner.ExecResult, error) {
		if req.Command[2] == setupScript {
			close(entered)
			<-release
			return runner.ExecResult{}, context.Canceled
		}
		return hook(ref, req)
	}
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Template: "myapp", Harness: "echo", Repos: []RepoPick{{Repo: "a/b"}}})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	go func() { time.Sleep(20 * time.Millisecond); close(release) }()
	if err := e.svc.StopSession(ctx, e.alice, s.ID); err != nil {
		t.Fatal(err)
	}
	if s := waitStatus(t, e, s.ID, store.SessionEnded); s.WorkspaceStatus != store.SandboxStopped || s.AgentRef != "" {
		t.Fatalf("after stop: %+v", s)
	}
}

func TestChoicesSurviveRestart(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	current := func(s *store.Session) string {
		var opts []struct {
			ID      string `json:"id"`
			Current string `json:"currentValue"`
		}
		_ = json.Unmarshal(s.Config, &opts)
		var out []string
		for _, o := range opts {
			out = append(out, o.ID+"="+o.Current)
		}
		return strings.Join(out, " ")
	}
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Template: "myapp", Harness: "echo", ModeID: "yolo",
		Config: map[string]string{"model": "large", "gone": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	s = waitStatus(t, e, s.ID, store.SessionIdle)
	if current(s) != "model=large effort=low" || s.ModeID != "yolo" {
		t.Fatalf("started with %s, mode %s", current(s), s.ModeID)
	}
	if err := e.svc.SetConfig(ctx, e.alice, s.ID, proto.ConfigReq{ID: "effort", Value: "high"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetConfig(ctx, e.alice, s.ID, proto.ConfigReq{ID: "effort", Value: "absurd"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown value: %v", err)
	}
	if err := e.svc.StopSession(ctx, e.alice, s.ID); err != nil {
		t.Fatal(err)
	}
	// Choices can be changed while paused.
	if err := e.svc.SetConfig(ctx, e.alice, s.ID, proto.ConfigReq{ID: "model", Value: "small"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.GetSession(ctx, e.alice, s.ID); current(got) != "model=small effort=high" {
		t.Fatalf("paused: %s", current(got))
	}
	if err := e.svc.Prompt(ctx, e.alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindTurnCompleted)
	s = waitStatus(t, e, s.ID, store.SessionIdle)
	if current(s) != "model=small effort=high" || s.ModeID != "yolo" {
		t.Fatalf("restarted with %s, mode %s", current(s), s.ModeID)
	}
	if !strings.Contains(string(s.Usage), `"size":40000`) {
		t.Fatalf("usage: %s", s.Usage)
	}
	if o, _ := e.svc.HarnessOptions(ctx, e.alice); len(o["echo"].Config) == 0 || len(o["echo"].Modes) == 0 {
		t.Fatalf("options not remembered: %v", o)
	}
	if o, _ := e.svc.HarnessOptions(ctx, e.bob); len(o) != 0 {
		t.Fatalf("bob sees alice's options: %v", o)
	}
}

func TestGitHubPicker(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	if rs, err := g.svc.GitHubRepos(ctx, g.alice); err != nil || len(rs) != 1 || rs[0].FullName != "acme/app" {
		t.Fatalf("%v %v", rs, err)
	}
	if bs, err := g.svc.GitHubBranches(ctx, g.alice, "acme/app"); err != nil || len(bs) != 2 {
		t.Fatalf("%v %v", bs, err)
	}
	for _, r := range []string{"acme/../x", "../x", "acme", "acme/app/pulls", "acme/.."} {
		if _, err := g.svc.GitHubBranches(ctx, g.alice, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", r, err)
		}
	}
	if _, err := g.svc.GitHubRepos(ctx, g.bob); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bob has no token: %v", err)
	}
}

// The token reaches git for github.com only.
func TestGitCredentials(t *testing.T) {
	g := newGitEnv(t)
	ask := func(host string) string {
		c := exec.Command("git", "credential", "fill")
		c.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		c.Env = append(g.environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true")
		for k, v := range g.svc.sandboxEnv(context.Background(), g.alice) {
			c.Env = append(c.Env, k+"="+v)
		}
		out, _ := c.Output()
		return string(out)
	}
	if got := ask("github.com"); !strings.Contains(got, "username=x-access-token\npassword=github_pat_secret\n") {
		t.Fatalf("github.com: %q", got)
	}
	if got := ask("example.com"); strings.Contains(got, "secret") {
		t.Fatalf("token sent to another host: %q", got)
	}
}

func TestPushDenied(t *testing.T) {
	denied := &gitError{Exit: 128, Msg: "remote: Permission to a/b.git denied to a.\nfatal: unable to access 'https://github.com/a/b.git/': The requested URL returned error: 403"}
	if !pushDenied(denied) {
		t.Fatal("not recognized")
	}
	for _, err := range []error{nil, errors.New("x"), &gitError{Exit: 1, Msg: "! [rejected] main -> main (fetch first)"}} {
		if pushDenied(err) {
			t.Fatalf("%v", err)
		}
	}
}
