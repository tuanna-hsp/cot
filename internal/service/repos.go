package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/github"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

const (
	home         = "/home/dev"
	maxRepos     = 10
	cloneTimeout = 20 * time.Minute
)

// RepoPick is a repository the user wants to work on: a GitHub repository, an
// https clone URL, or one that is already in the environment.
type RepoPick struct {
	Repo   string `json:"repo,omitempty"`   // owner/name or https URL
	Path   string `json:"path,omitempty"`   // in the environment
	Branch string `json:"branch,omitempty"` // base branch; default: the repository's
}

// EnvRepo is a repository found in an environment.
type EnvRepo struct {
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	head   string
}

// cloneURL validates a pick and returns its clone URL.
func (p RepoPick) cloneURL() (string, error) {
	if p.Repo == "" {
		if !path.IsAbs(p.Path) || path.Clean(p.Path) != p.Path {
			return "", invalid("invalid repository path %q", p.Path)
		}
		return "", nil
	}
	if github.ValidRepo(p.Repo) {
		return "https://github.com/" + p.Repo + ".git", nil
	}
	if r := github.RepoOf(p.Repo); r != "" {
		return "https://github.com/" + r + ".git", nil
	}
	u, err := url.Parse(p.Repo)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") == "" {
		return "", invalid("%q is not owner/name or an https clone URL", p.Repo)
	}
	return u.String(), nil
}

// sessionRepos validates picks.
func sessionRepos(picks []RepoPick) ([]store.SessionRepo, error) {
	if len(picks) > maxRepos {
		return nil, invalid("pick at most %d repositories", maxRepos)
	}
	seen := map[string]bool{}
	var out []store.SessionRepo
	for i, p := range picks {
		u, err := p.cloneURL()
		if err != nil {
			return nil, err
		}
		if p.Branch = strings.TrimSpace(p.Branch); !validBranch(p.Branch) {
			return nil, invalid("invalid branch name %q", p.Branch)
		}
		r := store.SessionRepo{Position: i, Picked: true, URL: u, BaseBranch: p.Branch}
		if u == "" {
			r.Path = p.Path
		}
		if k := strings.ToLower(u) + r.Path; seen[k] {
			return nil, invalid("%s is picked twice", repoLabel(r))
		} else {
			seen[k] = true
		}
		out = append(out, r)
	}
	return out, nil
}

func validBranch(b string) bool {
	return b == "" || (!strings.HasPrefix(b, "-") && !strings.ContainsAny(b, " ~^:?*[\\\x00\n\t") && !strings.Contains(b, "..") && len(b) < 250)
}

// cleanRemote drops credentials from a remote URL.
func cleanRemote(r string) string {
	if u, err := url.Parse(r); err == nil && u.User != nil && u.Scheme != "ssh" {
		u.User = nil
		return u.String()
	}
	return r
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// branchName makes the name of a session's work branch from its title.
func branchName(title, suffix string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
		if i := strings.LastIndex(s, "-"); i > 15 {
			s = s[:i]
		}
	}
	if s == "" {
		s = "session"
	}
	return "cot/" + s + "-" + suffix
}

// ---------------------------------------------------------------------------
// Running git in a sandbox

// gitError is a failed git command, with git's own explanation.
type gitError struct {
	Exit int
	Msg  string
}

func (e *gitError) Error() string { return e.Msg }

// git runs a script as dev with the owner's credentials. Arguments are passed
// as "$1"..., never interpolated.
func (s *Service) git(ctx context.Context, owner *store.User, x *store.Sandbox, timeout time.Duration, script string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env := s.sandboxEnv(ctx, owner, x)
	env["GIT_TERMINAL_PROMPT"] = "0"
	res, err := s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{
		Command: append([]string{"sh", "-c", script, "sh"}, args...), UID: 1000, Cwd: home, Env: env})
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", invalid("git did not finish within %s", timeout)
		}
		return "", err
	}
	if res.Exit != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if len(msg) > 2000 {
			msg = "…" + msg[len(msg)-2000:]
		}
		if res.Exit == 127 && strings.Contains(msg, "git") {
			msg = "git is not installed in this session; install it in the environment and take a new snapshot"
		}
		return "", &gitError{Exit: res.Exit, Msg: msg}
	}
	return res.Stdout, nil
}

// gitEnv lets git in a sandbox use the owner's GitHub token (from GH_TOKEN,
// for github.com only) without needing gh, also for ssh-style remotes.
func gitEnv(env map[string]string) {
	if env["GH_TOKEN"] == "" {
		return
	}
	kv := [][2]string{
		{"credential.https://github.com.helper", ""}, // drop earlier helpers
		{"credential.https://github.com.helper", `!f() { [ "$1" = get ] && [ -n "$GH_TOKEN" ] && printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"; true; }; f`},
		{"url.https://github.com/.insteadOf", "git@github.com:"},
	}
	env["GIT_CONFIG_COUNT"] = fmt.Sprint(len(kv))
	for i, p := range kv {
		env[fmt.Sprintf("GIT_CONFIG_KEY_%d", i)] = p[0]
		env[fmt.Sprintf("GIT_CONFIG_VALUE_%d", i)] = p[1]
	}
}

// githubToken returns the user's GitHub token, or "".
func (s *Service) githubToken(ctx context.Context, u *store.User) string {
	b, err := s.Runner.ReadVaultFile(ctx, u.ID, "gh", harness.TokenFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.Log.Warn("read GitHub token", "user", u.ID, "err", err)
		}
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (s *Service) needGitHub(ctx context.Context, u *store.User) (string, error) {
	tok := s.githubToken(ctx, u)
	if tok == "" {
		return "", invalid("GitHub is not connected; add a token in Settings → Credentials first")
	}
	return tok, nil
}

func ghErr(err error) error {
	var ge *github.Error
	if errors.As(err, &ge) && ge.Status < 500 {
		return invalid("%v", ge)
	}
	return err
}

// ensureGitIdentity fills in a missing Git name and email from GitHub, so
// that commits are attributed to the user.
func (s *Service) ensureGitIdentity(ctx context.Context, u *store.User) {
	if u.GitName != "" && u.GitEmail != "" {
		return
	}
	tok := s.githubToken(ctx, u)
	if tok == "" {
		return
	}
	g, err := s.GitHub.User(ctx, tok)
	if err != nil || g.Login == "" {
		s.Log.Warn("look up Git identity", "user", u.ID, "err", err)
		return
	}
	if u.GitName == "" {
		if u.GitName = g.Name; u.GitName == "" {
			u.GitName = g.Login
		}
	}
	if u.GitEmail == "" {
		u.GitEmail = fmt.Sprintf("%d+%s@users.noreply.github.com", g.ID, g.Login)
	}
	if err := s.Store.UpdateUser(ctx, u); err != nil {
		s.Log.Warn("save Git identity", "user", u.ID, "err", err)
	}
}

// ---------------------------------------------------------------------------
// Picker

// GitHubRepos lists the repositories the actor's GitHub token can reach.
func (s *Service) GitHubRepos(ctx context.Context, actor *store.User) ([]github.Repo, error) {
	tok, err := s.needGitHub(ctx, actor)
	if err != nil {
		return nil, err
	}
	rs, err := s.GitHub.Repos(ctx, tok)
	// Settings → Credentials shows whether the token works.
	var ge *github.Error
	if err == nil {
		_ = s.Store.SetAuthStatus(ctx, actor.ID, "gh", "ok")
	} else if errors.As(err, &ge) && ge.Status == http.StatusUnauthorized {
		_ = s.Store.SetAuthStatus(ctx, actor.ID, "gh", "error")
	}
	return rs, ghErr(err)
}

// GitHubBranches lists a repository's branches.
func (s *Service) GitHubBranches(ctx context.Context, actor *store.User, repo string) ([]string, error) {
	tok, err := s.needGitHub(ctx, actor)
	if err != nil {
		return nil, err
	}
	if !github.ValidRepo(repo) {
		return nil, invalid("invalid repository name")
	}
	bs, err := s.GitHub.Branches(ctx, tok, repo)
	return bs, ghErr(err)
}

// listReposScript prints path, HEAD, branch and origin URL of every
// repository under the home directory, tab-separated.
const listReposScript = `command -v git >/dev/null || exit 0
` + findRepos + ` | while IFS= read -r r; do
  cd "$r" 2>/dev/null || continue
  printf '%s\t%s\t%s\t%s\n' "$r" "$(git rev-parse -q --verify HEAD 2>/dev/null)" "$(git symbolic-ref -q --short HEAD 2>/dev/null)" "$(git config --get remote.origin.url 2>/dev/null)"
done`

func parseRepos(out string) []EnvRepo {
	rs := []EnvRepo{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Split(l, "\t"); len(f) == 4 && strings.HasPrefix(f[0], "/") {
			rs = append(rs, EnvRepo{Path: f[0], head: f[1], Branch: f[2], Remote: cleanRemote(f[3])})
		}
	}
	return rs
}

func (s *Service) listRepos(ctx context.Context, x *store.Sandbox) ([]EnvRepo, error) {
	res, err := s.execAsDev(ctx, x, listReposScript)
	if err != nil {
		return nil, err
	}
	return parseRepos(res.Stdout), nil
}

// environmentRepos lists a running environment's repositories for the picker.
func (s *Service) environmentRepos(ctx context.Context, t *store.Environment) json.RawMessage {
	rs, err := s.listRepos(ctx, &store.Sandbox{DriverRef: t.DriverRef})
	if err != nil {
		s.Log.Warn("list environment repositories", "environment", t.Name, "err", err)
		return nil
	}
	b, _ := json.Marshal(rs)
	return b
}

// ---------------------------------------------------------------------------
// Setup

// setupScript clones $1 into $2 (or updates the repository that is there),
// and puts it on work branch $4 made from base branch $3. It is safe to
// repeat. It prints the base branch and its commit.
const setupScript = `set -e
url=$1 dir=$2 base=$3 work=$4
if [ -e "$dir/.git" ]; then
  cd "$dir"
  if [ -n "$url" ]; then git fetch -q origin; fi
  if [ -z "$base" ]; then
    base=$(git symbolic-ref -q --short refs/remotes/origin/HEAD | sed 's#^origin/##') || true
    [ -n "$base" ] || base=$(git symbolic-ref -q --short HEAD) || true
  fi
else
  tmp=$(mktemp -d /var/tmp/cot-clone.XXXXXX)
  trap 'rm -rf "$tmp"' EXIT
  if [ -n "$base" ]; then git clone -q -b "$base" -- "$url" "$tmp/repo"; else git clone -q -- "$url" "$tmp/repo"; fi
  [ ! -e "$dir" ] || { echo "$dir already exists" >&2; exit 1; }
  mv -- "$tmp/repo" "$dir"
  cd "$dir"
  [ -n "$base" ] || base=$(git symbolic-ref -q --short HEAD) || true
fi
start=
for r in "refs/remotes/origin/$base" "refs/heads/$base"; do
  if [ -n "$base" ] && git rev-parse -q --verify "$r^{commit}" >/dev/null; then start=$r; break; fi
done
if git rev-parse -q --verify "refs/heads/$work" >/dev/null; then git switch -q "$work"
elif [ -n "$start" ]; then git switch -q --no-track -c "$work" "$start"
elif git rev-parse -q --verify HEAD >/dev/null; then echo "branch $base does not exist" >&2; exit 1
else git switch -q -c "$work"; fi
sha=
[ -z "$start" ] || sha=$(git rev-parse "$start^{commit}")
printf 'ok\t%s\t%s\n' "$base" "$sha"`

func repoLabel(r store.SessionRepo) string {
	if n := github.RepoOf(r.URL); n != "" {
		return n
	}
	if r.URL != "" {
		return r.URL
	}
	return r.Path
}

// setupRepos clones and prepares a session's picked repositories that are not
// ready, then records the ones that came with the environment. It returns the
// working directory and further workspace roots.
func (s *Service) setupRepos(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) (string, []string, error) {
	repos, err := s.Store.ListSessionRepos(ctx, e.ID)
	if err != nil {
		return "", nil, err
	}
	env, err := s.listRepos(ctx, x)
	if err != nil {
		return "", nil, fmt.Errorf("look for repositories: %w", err)
	}
	at := map[string]EnvRepo{}
	for _, r := range env {
		at[r.Path] = r
	}
	taken := func(p string) bool {
		_, ok := at[p]
		for _, r := range repos {
			ok = ok || r.Path == p
		}
		return ok
	}
	for i, r := range repos {
		if r.Ready || !r.Picked {
			continue
		}
		name := github.RepoOf(r.URL)
		verb := "Cloning "
		if r.Path == "" {
			// Reuse the environment's copy if it has one.
			for _, er := range env {
				if er.Remote == r.URL || (name != "" && strings.EqualFold(github.RepoOf(er.Remote), name)) {
					r.Path = er.Path
				}
			}
		}
		if r.Path == "" {
			dir := strings.TrimSuffix(path.Base(strings.TrimRight(r.URL, "/")), ".git")
			r.Path = path.Join(home, dir)
			if taken(r.Path) && name != "" {
				r.Path = path.Join(home, strings.ReplaceAll(name, "/", "-"))
			}
			for n := 2; taken(r.Path); n++ {
				r.Path = path.Join(home, fmt.Sprintf("%s-%d", dir, n))
			}
		} else if _, ok := at[r.Path]; ok {
			verb = "Preparing "
		} else if r.URL == "" {
			return "", nil, invalid("this environment has no repository at %s", r.Path)
		}
		s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: verb + repoLabel(r) + "…", Level: "info"})
		out, err := s.git(ctx, owner, x, cloneTimeout, setupScript, r.URL, r.Path, r.BaseBranch, e.Branch)
		if err != nil {
			return "", nil, fmt.Errorf("set up %s: %w", repoLabel(r), err)
		}
		f := strings.Split(strings.TrimRight(out, "\n"), "\t")
		if len(f) != 3 || f[0] != "ok" {
			return "", nil, fmt.Errorf("set up %s: unexpected output", repoLabel(r))
		}
		r.BaseBranch, r.BaseSHA, r.Ready = f[1], f[2], true
		if err := s.Store.PutSessionRepo(ctx, e.ID, r); err != nil {
			return "", nil, err
		}
		repos[i] = r
	}

	// The session's changes in other repositories begin at their current HEAD.
	if e.AgentRef == "" {
		known := map[string]bool{}
		for _, r := range repos {
			known[r.Path] = true
		}
		next := len(repos)
		for _, er := range env {
			if known[er.Path] {
				continue
			}
			r := store.SessionRepo{Path: er.Path, Position: next, URL: er.Remote, BaseBranch: er.Branch, BaseSHA: er.head, Ready: true}
			if err := s.Store.PutSessionRepo(ctx, e.ID, r); err != nil {
				return "", nil, err
			}
			next++
		}
	}

	cwd := e.Cwd
	var dirs []string
	for _, r := range repos {
		if !r.Picked {
			continue
		}
		if cwd == "" {
			cwd = r.Path
		}
		if r.Path != cwd {
			dirs = append(dirs, r.Path)
		}
	}
	if cwd == "" && len(env) == 1 {
		cwd = env[0].Path
	}
	if cwd == "" {
		cwd = home
	}
	return cwd, dirs, nil
}
