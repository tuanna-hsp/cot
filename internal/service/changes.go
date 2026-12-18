package service

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/github"
	"github.com/tuanna-hsp/cot/internal/store"
)

// KindChanges is an ephemeral hub event: a session's change totals are new.
const KindChanges = "session.changes"

const maxPatch = 2 << 20

// RepoChanges is what a session changed in one repository.
type RepoChanges struct {
	Path        string     `json:"path"`
	Name        string     `json:"name"`
	GitHub      string     `json:"github,omitempty"` // owner/name
	Remote      string     `json:"remote,omitempty"`
	Branch      string     `json:"branch"` // "" if detached
	Base        string     `json:"base"`   // base branch, "" if unknown
	OnBase      bool       `json:"on_base"`
	Head        string     `json:"head,omitempty"`
	Uncommitted int        `json:"uncommitted"` // files
	Ahead       int        `json:"ahead"`       // commits since the base
	Unpushed    int        `json:"unpushed"`    // commits not on the remote branch
	Pushed      bool       `json:"pushed"`      // the branch exists on the remote
	Files       int        `json:"files"`
	Additions   int        `json:"additions"`
	Deletions   int        `json:"deletions"`
	Patch       string     `json:"patch"`
	Truncated   bool       `json:"truncated,omitempty"`
	LastCommit  string     `json:"last_commit,omitempty"` // subject
	Commits     string     `json:"commits,omitempty"`     // subjects since the base, one per line
	PR          *github.PR `json:"pr,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// Totals sums a session's changes.
type Totals struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
	// RepoCount counts all repositories; Branch is the first one's.
	RepoCount int    `json:"repo_count"`
	Branch    string `json:"branch,omitempty"`
	// Git is each repository without its patch: what is left to commit, push
	// or open a pull request for. Only stored, for the session page.
	Git []RepoChanges `json:"git,omitempty"`
}

// Changes is what a session changed.
type Changes struct {
	Repos []RepoChanges `json:"repos"`
	Totals
}

// changesScript describes repository $1 relative to base branch $2 (or commit
// $3). With $4=uncommitted the diff starts at HEAD. $5 limits the patch size
// in bytes. Untracked files are included through a scratch index, so the
// repository itself is not touched.
const changesScript = `set -e
cd "$1"
export GIT_OPTIONAL_LOCKS=0
empty=$(git hash-object -t tree /dev/null)
head=$(git rev-parse -q --verify HEAD) || head=
branch=$(git symbolic-ref -q --short HEAD) || branch=
base=$2
[ -n "$base" ] || base=$(git symbolic-ref -q --short refs/remotes/origin/HEAD | sed 's#^origin/##')
from=
if [ -n "$head" ]; then
  if [ -n "$base" ] && git rev-parse -q --verify "refs/remotes/origin/$base" >/dev/null; then from=$(git merge-base HEAD "refs/remotes/origin/$base") || from=; fi
  # Commits the environment had before the session are not its changes.
  if [ -n "$3" ] && git cat-file -e "$3^{commit}" 2>/dev/null; then
    own=$(git merge-base HEAD "$3") || own=
    if [ -z "$from" ] || { [ -n "$own" ] && git merge-base --is-ancestor "$from" "$own"; }; then from=$own; fi
  fi
fi
ahead=0
if [ -n "$head" ]; then
  if [ -n "$from" ]; then ahead=$(git rev-list --count "$from..HEAD"); else ahead=$(git rev-list --count HEAD); fi
fi
pushed=0 unpushed=$ahead
if [ -n "$branch" ] && git rev-parse -q --verify "refs/remotes/origin/$branch" >/dev/null; then
  pushed=1; [ -z "$head" ] || unpushed=$(git rev-list --count "refs/remotes/origin/$branch..HEAD")
fi
dirty=$(git status --porcelain -uall | wc -l)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
idx=$(git rev-parse --git-path index)
[ ! -s "$idx" ] || cp "$idx" "$tmp/index"
export GIT_INDEX_FILE="$tmp/index"
git add -N . 2>/dev/null || true
start=${from:-$empty}
[ "$4" != uncommitted ] || start=${head:-$empty}
d() { git -c core.quotePath=false diff --no-ext-diff --no-textconv --no-color -M "$@" "$start" --; }
printf 'branch\t%s\nbase\t%s\nhead\t%s\n' "$branch" "$base" "$head"
printf 'remote\t%s\n' "$(git config --get remote.origin.url || true)"
printf 'ahead\t%d\nunpushed\t%d\npushed\t%d\nuncommitted\t%d\n' "$ahead" "$unpushed" "$pushed" "$dirty"
d --numstat | awk -F '\t' '{f++; a+=$1; r+=$2} END {printf "files\t%d\nadditions\t%d\ndeletions\t%d\n", f, a, r}'
if [ -n "$head" ]; then
  git log -n 30 --format='commit%x09%s' ${from:+"$from..HEAD"}
  git log -n 1 --format='last%x09%s'
fi
echo
[ "$5" -eq 0 ] || d | head -c "$5"`

func parseChanges(out string, limit int) (RepoChanges, bool) {
	var c RepoChanges
	headers, patch, ok := strings.Cut(out, "\n\n")
	if !ok {
		// Without changes the patch is empty and only one newline remains.
		headers, ok = strings.TrimSuffix(out, "\n"), strings.HasPrefix(out, "branch\t")
	}
	if !ok || !strings.HasPrefix(headers, "branch\t") {
		return c, false
	}
	var commits []string
	for _, l := range strings.Split(headers, "\n") {
		k, v, _ := strings.Cut(l, "\t")
		n, _ := strconv.Atoi(v)
		switch k {
		case "branch":
			c.Branch = v
		case "base":
			c.Base = v
		case "head":
			c.Head = v
		case "remote":
			c.Remote = cleanRemote(v)
			c.GitHub = github.RepoOf(c.Remote)
		case "ahead":
			c.Ahead = n
		case "unpushed":
			c.Unpushed = n
		case "pushed":
			c.Pushed = n == 1
		case "uncommitted":
			c.Uncommitted = n
		case "files":
			c.Files = n
		case "additions":
			c.Additions = n
		case "deletions":
			c.Deletions = n
		case "commit":
			commits = append(commits, v)
		case "last":
			c.LastCommit = v
		}
	}
	c.Commits = strings.Join(commits, "\n")
	c.Patch = strings.ToValidUTF8(patch, "�")
	if limit > 0 && len(patch) >= limit {
		c.Truncated = true
		if i := strings.LastIndexByte(c.Patch, '\n'); i >= 0 {
			c.Patch = c.Patch[:i+1]
		}
	}
	return c, true
}

// knownRepos joins the recorded repositories with what is there now.
func (s *Service) knownRepos(ctx context.Context, x *store.Sandbox, sessionID string) ([]store.SessionRepo, error) {
	recorded, err := s.Store.ListSessionRepos(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	now, err := s.listRepos(ctx, x)
	if err != nil {
		return nil, err
	}
	there := map[string]bool{}
	for _, r := range now {
		there[r.Path] = true
	}
	var out []store.SessionRepo
	for _, r := range recorded {
		if r.Path != "" && there[r.Path] {
			out = append(out, r)
			delete(there, r.Path)
		}
	}
	for _, r := range now { // made or cloned during the session
		if there[r.Path] {
			out = append(out, store.SessionRepo{Path: r.Path, URL: r.Remote})
		}
	}
	return out, nil
}

func (s *Service) repoChanges(ctx context.Context, owner *store.User, x *store.Sandbox, r store.SessionRepo, scope string, limit int) RepoChanges {
	out, err := s.git(ctx, owner, x, time.Minute, changesScript, r.Path, r.BaseBranch, r.BaseSHA, scope, strconv.Itoa(limit))
	c, ok := parseChanges(out, limit)
	if err != nil {
		c.Error = err.Error()
	} else if !ok {
		c.Error = "unexpected output from git"
	}
	c.Path, c.Name = r.Path, path.Base(r.Path)
	if c.GitHub != "" {
		c.Name = c.GitHub
	}
	c.OnBase = c.Branch == "" || c.Branch == c.Base
	return c
}

func (s *Service) collectChanges(ctx context.Context, owner *store.User, x *store.Sandbox, sessionID, scope string, limit int) (Changes, error) {
	out := Changes{Repos: []RepoChanges{}}
	repos, err := s.knownRepos(ctx, x, sessionID)
	if err != nil {
		return out, err
	}
	out.Repos = make([]RepoChanges, len(repos))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, r := range repos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			out.Repos[i] = s.repoChanges(ctx, owner, x, r, scope, limit)
		}()
	}
	wg.Wait()
	out.RepoCount = len(out.Repos)
	for i, r := range out.Repos {
		if i == 0 {
			out.Branch = r.Branch
		}
		out.Files += r.Files
		out.Additions += r.Additions
		out.Deletions += r.Deletions
	}
	return out, nil
}

func (s *Service) saveTotals(ctx context.Context, sessionID string, c Changes) json.RawMessage {
	t := c.Totals
	for _, r := range c.Repos {
		if r.Error == "" {
			r.Patch, r.Commits = "", ""
			t.Git = append(t.Git, r)
		}
	}
	b, _ := json.Marshal(t)
	s.prChecks.save.Lock()
	defer s.prChecks.save.Unlock()
	if err := s.Store.SetSessionChanges(ctx, sessionID, b); err != nil {
		s.Log.Warn("store change totals", "session", sessionID, "err", err)
	}
	return b
}

// refreshTotals updates a session's change totals after a turn.
func (s *Service) refreshTotals(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
	if err != nil || x.Status != store.SandboxRunning {
		return
	}
	owner, err := s.Store.GetUser(ctx, e.OwnerUserID)
	if err != nil {
		return
	}
	c, err := s.collectChanges(ctx, owner, x, sessionID, "all", 0)
	if err != nil {
		s.Log.Debug("change totals", "session", sessionID, "err", err)
		return
	}
	s.findPRs(ctx, owner, c.Repos)
	b := s.saveTotals(ctx, sessionID, c)
	// Only here: clients that show the changes load them again on this event.
	s.publish(sessionID, &store.SessionEvent{TS: time.Now().UTC().Format(time.RFC3339Nano), Kind: KindChanges, Payload: b})
}

// resumed returns the actor's session with its sandbox running.
func (s *Service) resumed(ctx context.Context, actor *store.User, id string) (*store.Session, *store.Sandbox, error) {
	e, err := s.ResumeSession(ctx, actor, id)
	if err != nil {
		return nil, nil, err
	}
	x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
	return e, x, err
}

// SessionChanges returns the session's diff per repository. Scope is "all"
// (since the session's base) or "uncommitted". It resumes a paused session.
func (s *Service) SessionChanges(ctx context.Context, actor *store.User, id, scope string) (Changes, error) {
	if scope == "" {
		scope = "all"
	}
	if scope != "all" && scope != "uncommitted" {
		return Changes{}, invalid("scope must be all or uncommitted")
	}
	e, x, err := s.resumed(ctx, actor, id)
	if err != nil {
		return Changes{}, err
	}
	defer s.trackAttach(x.ID)() // not paused meanwhile
	c, err := s.collectChanges(ctx, actor, x, e.ID, scope, maxPatch)
	if err != nil {
		return c, err
	}
	s.findPRs(ctx, actor, c.Repos)
	if scope == "all" {
		s.saveTotals(ctx, e.ID, c)
	}
	return c, nil
}

// prCheckEvery is how often an open session asks GitHub about its pull
// requests, so that one merged or closed outside Cot shows without a turn.
const prCheckEvery = time.Minute

type prChecks struct {
	mu   sync.Mutex
	last map[string]time.Time // by session
	// save keeps the stored totals from going back to an older version.
	save sync.Mutex
}

// openPR reports whether r has a pull request that may still change, or a
// pushed branch that may get one.
func openPR(r RepoChanges) bool {
	return r.GitHub != "" && r.Pushed && !r.OnBase && (r.PR == nil || r.PR.State != "merged")
}

// refreshPRs looks up the pull requests of a session that someone reads, in
// the background and at most every prCheckEvery.
func (s *Service) refreshPRs(e *store.Session) {
	var t Totals
	if len(e.Changes) == 0 || json.Unmarshal(e.Changes, &t) != nil || !slices.ContainsFunc(t.Git, openPR) {
		return
	}
	now := time.Now()
	s.prChecks.mu.Lock()
	if now.Sub(s.prChecks.last[e.ID]) < prCheckEvery {
		s.prChecks.mu.Unlock()
		return
	}
	if s.prChecks.last == nil {
		s.prChecks.last = map[string]time.Time{}
	}
	for id, at := range s.prChecks.last {
		if now.Sub(at) >= prCheckEvery {
			delete(s.prChecks.last, id)
		}
	}
	s.prChecks.last[e.ID] = now
	s.prChecks.mu.Unlock()
	go s.updatePRs(e.ID, e.OwnerUserID, slices.DeleteFunc(t.Git, func(r RepoChanges) bool { return !openPR(r) }))
}

func (s *Service) updatePRs(sessionID, ownerID string, repos []RepoChanges) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	owner, err := s.Store.GetUser(ctx, ownerID)
	if err != nil {
		return
	}
	s.findPRs(ctx, owner, repos)
	s.prChecks.save.Lock()
	defer s.prChecks.save.Unlock()
	e, err := s.Store.GetSession(ctx, sessionID)
	var t Totals
	if err != nil || json.Unmarshal(e.Changes, &t) != nil {
		return
	}
	changed := false
	for i, r := range t.Git {
		for _, n := range repos {
			// A failed lookup finds nothing; keep what is known.
			if n.Path == r.Path && n.Branch == r.Branch && n.PR != nil && (r.PR == nil || *r.PR != *n.PR) {
				t.Git[i].PR, changed = n.PR, true
			}
		}
	}
	if !changed {
		return
	}
	b, _ := json.Marshal(t)
	if err := s.Store.SetSessionChanges(ctx, sessionID, b); err != nil {
		s.Log.Warn("store change totals", "session", sessionID, "err", err)
		return
	}
	s.publish(sessionID, &store.SessionEvent{TS: time.Now().UTC().Format(time.RFC3339Nano), Kind: KindChanges, Payload: b})
}

// findPRs looks up the pull requests of the repositories' branches.
func (s *Service) findPRs(ctx context.Context, owner *store.User, repos []RepoChanges) {
	tok := s.githubToken(ctx, owner)
	if tok == "" {
		return
	}
	var wg sync.WaitGroup
	for i := range repos {
		r := &repos[i]
		if r.GitHub == "" || !r.Pushed || r.OnBase {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			pr, err := s.GitHub.FindPR(pctx, tok, r.GitHub, r.Branch)
			if err != nil {
				s.Log.Debug("find pull request", "err", err)
			}
			r.PR = pr
		}()
	}
	wg.Wait()
}

// ---------------------------------------------------------------------------
// Files to mention

const filesScript = `cd "$1" 2>/dev/null || exit 0
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then git -c core.quotePath=false ls-files -co --exclude-standard
else find . -maxdepth 4 -name '.*' ! -name . -prune -o -name node_modules -prune -o -type f -print | sed 's#^\./##'; fi | head -n 5000`

// SessionFiles lists files for @-mentions: relative in the working directory,
// absolute in the session's other repositories. A paused session has none.
func (s *Service) SessionFiles(ctx context.Context, actor *store.User, id string) ([]string, error) {
	out := []string{}
	e, x, err := s.ownSession(ctx, actor, id)
	if err != nil || x.Status != store.SandboxRunning || e.Cwd == "" {
		return out, err
	}
	if err := authz.Can(actor, authz.SandboxControl, authz.Resource{Owner: x.OwnerUserID}); err != nil {
		return nil, err
	}
	dirs := []string{e.Cwd}
	repos, err := s.Store.ListSessionRepos(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if r.Picked && r.Path != "" && r.Path != e.Cwd {
			dirs = append(dirs, r.Path)
		}
	}
	for i, d := range dirs {
		res, err := s.execAsDev(ctx, x, filesScript, d)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(res.Stdout, "\n") {
			if f == "" {
				continue
			}
			if i > 0 {
				f = path.Join(d, f)
			}
			out = append(out, f)
		}
	}
	return out, nil
}
