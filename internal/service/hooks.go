package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/store"
)

// An automation with a GitHub or Slack trigger starts when that service posts
// an event to its hook URL, /hooks/<hook_id>. The request carries no user:
// its signature, made with a secret that only the owner and the service know,
// is the proof. The run then belongs to the owner as any other run does.

const (
	TriggerSchedule = "schedule"
	TriggerGitHub   = "github"
	TriggerSlack    = "slack"

	// A hook starts at most this many runs an hour, so that an event loop,
	// such as an agent's comment that triggers the next run, stops soon.
	hookRunsPerHour = 20
	// Runs started by events may overlap, unlike scheduled ones.
	hookRunsAtOnce = 3
	// Event text the agent gets, at most.
	maxEventText = 8000
	// How old a Slack request may be (Slack's own advice: five minutes).
	slackMaxAge = 5 * time.Minute
)

// GitHubEvents are the GitHub events a trigger can start on, as
// "<event>.<action>", with what the UI shows.
var GitHubEvents = map[string]string{
	"pull_request.opened":           "Pull request opened",
	"pull_request.labeled":          "Pull request labeled",
	"pull_request_review.submitted": "Pull request review submitted",
	"issues.opened":                 "Issue opened",
	"issues.labeled":                "Issue labeled",
	"issue_comment.created":         "Comment on an issue or pull request",
	"push":                          "Push",
	"workflow_run.failed":           "Workflow run failed",
}

// GitHubTrigger says which GitHub events start a run.
type GitHubTrigger struct {
	Events []string `json:"events"`
	Repo   string   `json:"repo,omitempty"`   // owner/name; empty: any that sends
	Label  string   `json:"label,omitempty"`  // for the labeled events
	Branch string   `json:"branch,omitempty"` // for push and workflow runs
	Phrase string   `json:"phrase,omitempty"` // comments and reviews must contain it, such as @cot
}

// SlackTrigger says which Slack messages start a run: mentions of the app and
// its slash command.
type SlackTrigger struct {
	Channels []string `json:"channels,omitempty"` // IDs; empty: any
	Users    []string `json:"users,omitempty"`    // IDs; empty: anyone in the workspace
}

// triggerConfig is what automations.trigger_config holds.
type triggerConfig struct {
	GitHub *GitHubTrigger `json:"github,omitempty"`
	Slack  *SlackTrigger  `json:"slack,omitempty"`
}

// hookSecrets is what automations.hook_secrets holds, sealed.
type hookSecrets struct {
	Secret   string `json:"secret"`              // GitHub webhook secret or Slack signing secret
	BotToken string `json:"bot_token,omitempty"` // Slack, for replies
}

// HookView is what the owner needs to set a trigger up.
type HookView struct {
	// URL is where the service posts events; empty when cotd has no public
	// address (see cotd --tailscale-funnel and --hooks-url).
	URL         string `json:"url"`
	HasSecret   bool   `json:"has_secret"`
	HasBotToken bool   `json:"has_bot_token,omitempty"`
}

var slackID = regexp.MustCompile(`^[A-Z0-9]{2,20}$`)

func hookLabel(automationID string) string { return "automation-hook\x00" + automationID }

// checkTrigger checks the trigger part of a request.
func checkTrigger(req *AutomationReq) error {
	if req.Trigger == "" {
		req.Trigger = TriggerSchedule
	}
	switch req.Trigger {
	case TriggerSchedule:
		req.GitHub, req.Slack = nil, nil
		_, _, err := loadSchedule(req.Schedule, req.Timezone)
		return err
	case TriggerGitHub:
		req.Schedule, req.Slack = "", nil
		g := req.GitHub
		if g == nil || len(g.Events) == 0 {
			return invalid("pick at least one GitHub event")
		}
		seen := map[string]bool{}
		for _, e := range g.Events {
			if _, ok := GitHubEvents[e]; !ok || seen[e] {
				return invalid("%q is not a GitHub event a trigger can use", e)
			}
			seen[e] = true
		}
		slices.Sort(g.Events)
		g.Repo, g.Label, g.Branch, g.Phrase = strings.TrimSpace(g.Repo), strings.TrimSpace(g.Label), strings.TrimSpace(g.Branch), strings.TrimSpace(g.Phrase)
		if g.Repo != "" && !repoName.MatchString(g.Repo) {
			return invalid("write the repository as owner/name, such as octocat/hello-world")
		}
		if g.Branch != "" && !validBranch(g.Branch) {
			return invalid("invalid branch name %q", g.Branch)
		}
		if len(g.Label) > 100 || len(g.Phrase) > 100 {
			return invalid("the label and the phrase have at most 100 characters")
		}
		return nil
	case TriggerSlack:
		req.Schedule, req.GitHub = "", nil
		if req.Slack == nil {
			req.Slack = &SlackTrigger{}
		}
		for _, ids := range [][]string{req.Slack.Channels, req.Slack.Users} {
			if len(ids) > 50 {
				return invalid("list at most 50 channels and 50 people")
			}
			for _, id := range ids {
				if !slackID.MatchString(id) {
					return invalid("%q is not a Slack ID; IDs look like C0123ABCD (channels) or U0123ABCD (people)", id)
				}
			}
		}
		if t := req.SlackBotToken; t != "" && !strings.HasPrefix(t, "xoxb-") {
			return invalid("the bot token starts with xoxb-; find it under OAuth & Permissions in your Slack app")
		}
		return nil
	}
	return invalid("the trigger is schedule, github or slack")
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// saveHook gives an event automation its hook ID and secrets, keeping those
// it has. A schedule drops them.
func (s *Service) saveHook(a *store.Automation, req AutomationReq) error {
	if req.Trigger == TriggerSchedule {
		a.HookID, a.HookSecrets = "", nil
		return nil
	}
	var sec hookSecrets
	if a.HookSecrets != nil && a.Trigger == req.Trigger {
		v, err := s.Secrets.Open(hookLabel(a.ID), a.HookSecrets)
		if err != nil {
			return fmt.Errorf("open the trigger's secrets: %w", err)
		}
		if err := json.Unmarshal([]byte(v), &sec); err != nil {
			return err
		}
	}
	switch req.Trigger {
	case TriggerGitHub:
		if sec.Secret == "" {
			sec.Secret = randomToken()
		}
		sec.BotToken = ""
	case TriggerSlack:
		if v := strings.TrimSpace(req.SlackSigningSecret); v != "" {
			sec.Secret = v
		}
		if v := strings.TrimSpace(req.SlackBotToken); v != "" {
			sec.BotToken = v
		}
		if sec.Secret == "" {
			return invalid("paste the signing secret from Basic Information in your Slack app")
		}
	}
	b, _ := json.Marshal(sec)
	sealed, err := s.Secrets.Seal(hookLabel(a.ID), string(b))
	if err != nil {
		return fmt.Errorf("Cot cannot keep the trigger's secret: %w", err)
	}
	if a.HookID == "" || a.Trigger != req.Trigger {
		a.HookID = "h" + ident.Random(16)
	}
	a.HookSecrets = sealed
	return nil
}

func (s *Service) openHook(a *store.Automation) (hookSecrets, error) {
	var sec hookSecrets
	v, err := s.Secrets.Open(hookLabel(a.ID), a.HookSecrets)
	if err != nil {
		return sec, err
	}
	return sec, json.Unmarshal([]byte(v), &sec)
}

func (s *Service) hookView(a *store.Automation) *HookView {
	if a.HookID == "" {
		return nil
	}
	v := &HookView{}
	if s.HooksURL != nil {
		if base := s.HooksURL(); base != "" {
			v.URL = strings.TrimSuffix(base, "/") + "/hooks/" + a.HookID
		}
	}
	if sec, err := s.openHook(a); err == nil {
		v.HasSecret, v.HasBotToken = sec.Secret != "", sec.BotToken != ""
	}
	return v
}

// HookSecret is a GitHub trigger's webhook secret, for its owner to paste
// into GitHub.
type HookSecret struct {
	Secret string `json:"secret"`
}

// GetHookSecret shows a GitHub trigger's secret. With rotate, it makes a new
// one first; GitHub's deliveries fail until it has the new one too.
func (s *Service) GetHookSecret(ctx context.Context, actor *store.User, id string, rotate bool) (*HookSecret, error) {
	a, err := s.ownAutomation(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if a.Trigger != TriggerGitHub || a.HookSecrets == nil {
		return nil, invalid("only GitHub triggers have a secret to show; Slack's is in your Slack app")
	}
	sec, err := s.openHook(a)
	if err != nil {
		return nil, fmt.Errorf("open the trigger's secret: %w", err)
	}
	if rotate {
		sec.Secret = randomToken()
		b, _ := json.Marshal(sec)
		if a.HookSecrets, err = s.Secrets.Seal(hookLabel(a.ID), string(b)); err != nil {
			return nil, err
		}
		if err := s.Store.PutAutomation(ctx, a); err != nil {
			return nil, err
		}
		s.Audit.Record(ctx, actor.ID, "automation.hook_rotate", "automation", a.ID, nil)
	}
	return &HookSecret{Secret: sec.Secret}, nil
}

// HookReply is the answer to a hook request.
type HookReply struct {
	Status int
	Body   any // JSON
}

func hookReply(status int, msg string) HookReply {
	return HookReply{Status: status, Body: map[string]string{"message": msg}}
}

// hookEvent is what an event adds to a run.
type hookEvent struct {
	Trigger string
	Detail  string    // for the run list
	Text    string    // for the agent, after the task
	Repo    *RepoPick // the event's repository, if the automation names none
	// reply, if set, is called with the run once it started or failed.
	reply func(ctx context.Context, run *store.AutomationRun)
}

// Hook handles a request to /hooks/<hookID>.
func (s *Service) Hook(ctx context.Context, hookID string, h http.Header, body []byte) HookReply {
	a, err := s.Store.AutomationByHook(ctx, hookID)
	if err != nil {
		return hookReply(http.StatusNotFound, "no automation has this hook; copy its URL again from Cot")
	}
	sec, err := s.openHook(a)
	if err != nil {
		s.Log.Error("hook: open secrets", "automation", a.ID, "err", err)
		return hookReply(http.StatusServiceUnavailable, "Cot cannot read this trigger's secret; see cotd's log")
	}
	switch a.Trigger {
	case TriggerGitHub:
		return s.githubHook(ctx, a, sec, h, body)
	case TriggerSlack:
		return s.slackHook(ctx, a, sec, h, body)
	}
	return hookReply(http.StatusNotFound, "this automation runs on a schedule")
}

func validMAC(secret string, msg []byte, sig string) bool {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(msg)
	want := hex.EncodeToString(m.Sum(nil))
	return hmac.Equal([]byte(want), []byte(sig))
}

// startFromHook starts a run for an event that passed its checks.
func (s *Service) startFromHook(ctx context.Context, a *store.Automation, delivery string, ev *hookEvent) HookReply {
	if !a.Enabled {
		return hookReply(http.StatusAccepted, "ignored: the automation is paused")
	}
	n, err := s.Store.CountAutomationRuns(ctx, a.ID, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		return hookReply(http.StatusInternalServerError, "Cot could not check this automation's runs")
	}
	if n >= hookRunsPerHour {
		s.Log.Warn("hook: too many runs", "automation", a.ID)
		return hookReply(http.StatusTooManyRequests, fmt.Sprintf("ignored: this automation started %d runs in the last hour, its limit", hookRunsPerHour))
	}
	if delivery != "" {
		fresh, err := s.Store.TakeHookDelivery(ctx, a.ID, delivery)
		if err != nil {
			return hookReply(http.StatusInternalServerError, "Cot could not record the delivery")
		}
		if !fresh {
			return hookReply(http.StatusOK, "already taken")
		}
	}
	// The service waits seconds at most; a sandbox takes longer.
	go s.runAutomation(context.WithoutCancel(ctx), a, ev.Trigger, ev)
	return hookReply(http.StatusAccepted, "started")
}

// --- GitHub ---

type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type ghRepo struct {
	FullName string `json:"full_name"`
}

type ghText struct {
	Number            int       `json:"number"`
	Title             string    `json:"title"`
	Body              string    `json:"body"`
	HTMLURL           string    `json:"html_url"`
	State             string    `json:"state"`
	User              ghUser    `json:"user"`
	AuthorAssociation string    `json:"author_association"`
	PullRequest       *struct{} `json:"pull_request"`
	Head              struct {
		Ref  string  `json:"ref"`
		Repo *ghRepo `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type ghPayload struct {
	Action      string                 `json:"action"`
	Repository  ghRepo                 `json:"repository"`
	Sender      ghUser                 `json:"sender"`
	Label       *struct{ Name string } `json:"label"`
	Issue       *ghText                `json:"issue"`
	PullRequest *ghText                `json:"pull_request"`
	Comment     *ghText                `json:"comment"`
	Review      *ghText                `json:"review"`
	Ref         string                 `json:"ref"`
	Deleted     bool                   `json:"deleted"`
	Compare     string                 `json:"compare"`
	HeadCommit  *struct {
		Message string `json:"message"`
	} `json:"head_commit"`
	WorkflowRun *struct {
		Name           string  `json:"name"`
		Conclusion     string  `json:"conclusion"`
		HeadBranch     string  `json:"head_branch"`
		HTMLURL        string  `json:"html_url"`
		HeadRepository *ghRepo `json:"head_repository"`
	} `json:"workflow_run"`
}

// trusted reports whether GitHub says the author has a place in the
// repository. Events written by anyone else start nothing: the run uses the
// owner's credentials.
func trusted(assoc string) bool {
	switch assoc {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "\n[… cut by Cot]"
}

func (s *Service) githubHook(ctx context.Context, a *store.Automation, sec hookSecrets, h http.Header, body []byte) HookReply {
	sig, ok := strings.CutPrefix(h.Get("X-Hub-Signature-256"), "sha256=")
	if !ok || !validMAC(sec.Secret, body, sig) {
		s.Log.Info("hook: bad signature", "automation", a.ID)
		return hookReply(http.StatusUnauthorized, "the signature does not match; give GitHub the secret shown in Cot, with content type application/json")
	}
	kind := h.Get("X-GitHub-Event")
	if kind == "ping" {
		return hookReply(http.StatusOK, "pong")
	}
	var p ghPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return hookReply(http.StatusBadRequest, "the payload is not JSON; set the content type to application/json in GitHub")
	}
	var cfg triggerConfig
	_ = json.Unmarshal(a.TriggerConfig, &cfg)
	if cfg.GitHub == nil {
		return hookReply(http.StatusAccepted, "ignored: the trigger has no events")
	}
	ev, why := matchGitHub(cfg.GitHub, kind, &p)
	if ev == nil {
		return hookReply(http.StatusAccepted, "ignored: "+why)
	}
	return s.startFromHook(ctx, a, "gh:"+h.Get("X-GitHub-Delivery"), ev)
}

// matchGitHub turns an event into a run, or says why it starts none.
func matchGitHub(g *GitHubTrigger, kind string, p *ghPayload) (*hookEvent, string) {
	key := kind
	if p.Action != "" {
		key += "." + p.Action
	}
	if kind == "workflow_run" && p.Action == "completed" && p.WorkflowRun != nil && p.WorkflowRun.Conclusion == "failure" {
		key = "workflow_run.failed"
	}
	if !slices.Contains(g.Events, key) {
		return nil, key + " is not one of the trigger's events"
	}
	repo := p.Repository.FullName
	if g.Repo != "" && !strings.EqualFold(g.Repo, repo) {
		return nil, "the event is from " + repo + ", not " + g.Repo
	}
	if p.Sender.Type == "Bot" {
		return nil, "the event comes from a bot"
	}
	ev := &hookEvent{Trigger: TriggerGitHub, Repo: &RepoPick{Repo: repo}}
	var lines []string
	add := func(k, v string) {
		if v != "" {
			lines = append(lines, k+": "+v)
		}
	}
	labeled := func() string {
		if p.Label == nil {
			return "the label is missing"
		}
		if g.Label != "" && !strings.EqualFold(g.Label, p.Label.Name) {
			return "the label is " + p.Label.Name + ", not " + g.Label
		}
		return ""
	}
	phrase := func(t string) string {
		if g.Phrase != "" && !strings.Contains(strings.ToLower(t), strings.ToLower(g.Phrase)) {
			return "the text does not contain " + g.Phrase
		}
		return ""
	}
	// pr adds a pull request, and starts the run on its branch when that is
	// in this repository.
	pr := func(x *ghText) {
		add("Pull request", fmt.Sprintf("#%d %s", x.Number, x.Title))
		add("URL", x.HTMLURL)
		add("Author", x.User.Login)
		add("Branch", x.Head.Ref+" into "+x.Base.Ref)
		if x.Head.Repo != nil && strings.EqualFold(x.Head.Repo.FullName, repo) && validBranch(x.Head.Ref) {
			ev.Repo.Branch = x.Head.Ref
		}
	}
	var text string
	switch key {
	case "pull_request.opened", "pull_request.labeled":
		x := p.PullRequest
		if x == nil {
			return nil, "the pull request is missing"
		}
		if key == "pull_request.opened" {
			if !trusted(x.AuthorAssociation) {
				return nil, x.User.Login + " is not a collaborator of " + repo
			}
			ev.Detail = fmt.Sprintf("Pull request #%d opened by %s", x.Number, x.User.Login)
		} else {
			if why := labeled(); why != "" {
				return nil, why
			}
			ev.Detail = fmt.Sprintf("Pull request #%d labeled %s by %s", x.Number, p.Label.Name, p.Sender.Login)
		}
		pr(x)
		text = x.Body
	case "issues.opened", "issues.labeled":
		x := p.Issue
		if x == nil {
			return nil, "the issue is missing"
		}
		if key == "issues.opened" {
			if !trusted(x.AuthorAssociation) {
				return nil, x.User.Login + " is not a collaborator of " + repo
			}
			ev.Detail = fmt.Sprintf("Issue #%d opened by %s", x.Number, x.User.Login)
		} else {
			if why := labeled(); why != "" {
				return nil, why
			}
			ev.Detail = fmt.Sprintf("Issue #%d labeled %s by %s", x.Number, p.Label.Name, p.Sender.Login)
		}
		add("Issue", fmt.Sprintf("#%d %s", x.Number, x.Title))
		add("URL", x.HTMLURL)
		add("Author", x.User.Login)
		text = x.Body
	case "issue_comment.created":
		c, x := p.Comment, p.Issue
		if c == nil || x == nil {
			return nil, "the comment is missing"
		}
		if !trusted(c.AuthorAssociation) {
			return nil, c.User.Login + " is not a collaborator of " + repo
		}
		if why := phrase(c.Body); why != "" {
			return nil, why
		}
		what := "issue"
		if x.PullRequest != nil {
			what = "pull request"
		}
		ev.Detail = fmt.Sprintf("Comment on #%d by %s", x.Number, c.User.Login)
		add("Comment on "+what, fmt.Sprintf("#%d %s", x.Number, x.Title))
		add("URL", c.HTMLURL)
		add("Comment by", c.User.Login)
		text = c.Body
	case "pull_request_review.submitted":
		r, x := p.Review, p.PullRequest
		if r == nil || x == nil {
			return nil, "the review is missing"
		}
		if !trusted(r.AuthorAssociation) {
			return nil, r.User.Login + " is not a collaborator of " + repo
		}
		if why := phrase(r.Body); why != "" {
			return nil, why
		}
		ev.Detail = fmt.Sprintf("Review on #%d by %s", x.Number, r.User.Login)
		pr(x)
		add("Review", r.State+" by "+r.User.Login)
		add("Review URL", r.HTMLURL)
		text = r.Body
	case "push":
		branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
		if !ok || p.Deleted {
			return nil, "only pushes that update a branch start a run"
		}
		if g.Branch != "" && branch != g.Branch {
			return nil, "the push is to " + branch + ", not " + g.Branch
		}
		ev.Detail = "Push to " + branch + " by " + p.Sender.Login
		if validBranch(branch) {
			ev.Repo.Branch = branch
		}
		add("Branch", branch)
		add("Pushed by", p.Sender.Login)
		add("Compare", p.Compare)
		if p.HeadCommit != nil {
			text = p.HeadCommit.Message
		}
	case "workflow_run.failed":
		w := p.WorkflowRun
		// A fork's run could be anyone's.
		if w.HeadRepository == nil || !strings.EqualFold(w.HeadRepository.FullName, repo) {
			return nil, "the run is from a fork"
		}
		if g.Branch != "" && w.HeadBranch != g.Branch {
			return nil, "the run is on " + w.HeadBranch + ", not " + g.Branch
		}
		ev.Detail = "Workflow " + w.Name + " failed on " + w.HeadBranch
		if validBranch(w.HeadBranch) {
			ev.Repo.Branch = w.HeadBranch
		}
		add("Workflow", w.Name)
		add("Branch", w.HeadBranch)
		add("URL", w.HTMLURL)
	default:
		return nil, key + " is not supported"
	}
	ev.Text = "This run was started by a GitHub event.\n\nEvent: " + ev.Detail + "\nRepository: " + repo + "\n" + strings.Join(lines, "\n")
	if t := strings.TrimSpace(text); t != "" {
		ev.Text += "\n\nText of the event:\n" + clip(t, maxEventText)
	}
	return ev, ""
}

// --- Slack ---

type slackEnvelope struct {
	Type      string `json:"type"` // url_verification | event_callback
	Challenge string `json:"challenge"`
	EventID   string `json:"event_id"`
	Event     struct {
		Type     string `json:"type"` // app_mention
		User     string `json:"user"`
		BotID    string `json:"bot_id"`
		Text     string `json:"text"`
		Channel  string `json:"channel"`
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	} `json:"event"`
}

var slackMention = regexp.MustCompile(`<@[A-Z0-9]+>`)

// slackText makes a message plain: no mentions and no HTML escapes.
func slackText(t string) string {
	t = slackMention.ReplaceAllString(t, "")
	t = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(t)
	return strings.TrimSpace(t)
}

func (s *Service) slackHook(ctx context.Context, a *store.Automation, sec hookSecrets, h http.Header, body []byte) HookReply {
	ts := h.Get("X-Slack-Request-Timestamp")
	sent, err := strconv.ParseInt(ts, 10, 64)
	sig, ok := strings.CutPrefix(h.Get("X-Slack-Signature"), "v0=")
	if err != nil || !ok || !validMAC(sec.Secret, []byte("v0:"+ts+":"+string(body)), sig) {
		s.Log.Info("hook: bad signature", "automation", a.ID)
		return hookReply(http.StatusUnauthorized, "the signature does not match; paste the signing secret from your Slack app into Cot")
	}
	if age := time.Since(time.Unix(sent, 0)); age > slackMaxAge || age < -slackMaxAge {
		return hookReply(http.StatusUnauthorized, "the request is too old; check the clocks of this machine")
	}
	var cfg triggerConfig
	_ = json.Unmarshal(a.TriggerConfig, &cfg)
	allowed := func(channel, user string) string {
		if c := cfg.Slack; c != nil {
			if len(c.Channels) > 0 && !slices.Contains(c.Channels, channel) {
				return "this channel may not start the automation"
			}
			if len(c.Users) > 0 && !slices.Contains(c.Users, user) {
				return "you may not start this automation"
			}
		}
		return ""
	}

	// A slash command is a form; events are JSON.
	if strings.HasPrefix(h.Get("Content-Type"), "application/x-www-form-urlencoded") {
		f, err := url.ParseQuery(string(body))
		if err != nil {
			return hookReply(http.StatusBadRequest, "the form cannot be read")
		}
		ephemeral := func(msg string) HookReply {
			return HookReply{Status: http.StatusOK, Body: map[string]string{"response_type": "ephemeral", "text": msg}}
		}
		if why := allowed(f.Get("channel_id"), f.Get("user_id")); why != "" {
			return ephemeral("Cot: " + why + ".")
		}
		if !a.Enabled {
			return ephemeral("Cot: " + a.Name + " is paused.")
		}
		text := slackText(f.Get("text"))
		respond := f.Get("response_url")
		ev := &hookEvent{Trigger: TriggerSlack, Detail: "Slack command by " + f.Get("user_name"),
			Text: slackRequest(f.Get("user_name"), f.Get("channel_name"), text)}
		if strings.HasPrefix(respond, "https://hooks.slack.com/") {
			ev.reply = func(ctx context.Context, run *store.AutomationRun) {
				s.slackPost(ctx, respond, "", map[string]any{"response_type": "in_channel", "text": s.slackRunText(a, run)})
			}
		}
		r := s.startFromHook(ctx, a, "slack:"+f.Get("trigger_id"), ev)
		if r.Status >= 300 {
			return ephemeral("Cot: " + r.Body.(map[string]string)["message"])
		}
		return ephemeral("Starting " + a.Name + "…")
	}

	var env slackEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return hookReply(http.StatusBadRequest, "the event is not JSON")
	}
	switch env.Type {
	case "url_verification":
		return HookReply{Status: http.StatusOK, Body: map[string]string{"challenge": env.Challenge}}
	case "event_callback":
	default:
		return hookReply(http.StatusOK, "ignored: "+env.Type)
	}
	e := env.Event
	if e.Type != "app_mention" || e.BotID != "" {
		return hookReply(http.StatusOK, "ignored: only mentions of the app start a run")
	}
	if why := allowed(e.Channel, e.User); why != "" {
		return hookReply(http.StatusOK, "ignored: "+why)
	}
	text := slackText(e.Text)
	thread := e.ThreadTS
	if thread == "" {
		thread = e.TS
	}
	ev := &hookEvent{Trigger: TriggerSlack, Detail: "Slack mention by " + e.User,
		Text: slackRequest("<@"+e.User+">", "<#"+e.Channel+">", text)}
	if sec.BotToken != "" {
		ev.reply = func(ctx context.Context, run *store.AutomationRun) {
			s.slackPost(ctx, s.slackAPI()+"/chat.postMessage", sec.BotToken,
				map[string]any{"channel": e.Channel, "thread_ts": thread, "text": s.slackRunText(a, run)})
		}
	}
	// Slack retries what is not answered within 3 seconds.
	r := s.startFromHook(ctx, a, "slack:"+env.EventID, ev)
	if r.Status == http.StatusTooManyRequests {
		r.Status = http.StatusOK // a retry would not help
	}
	return r
}

func slackRequest(user, channel, text string) string {
	t := "This run was started from Slack by " + user
	if channel != "" {
		t += " in " + channel
	}
	if text == "" {
		return t + ", with no message."
	}
	return t + ". Their message:\n" + clip(text, maxEventText)
}

// slackRunText says how a run went, with a link to its session.
func (s *Service) slackRunText(a *store.Automation, run *store.AutomationRun) string {
	if run.SessionID == "" {
		return "Cot could not start " + a.Name + ": " + run.Error
	}
	if s.PublicURL != nil {
		if base := s.PublicURL(); base != "" {
			return "Started <" + strings.TrimSuffix(base, "/") + "/sessions/" + run.SessionID + "|" + a.Name + "> in Cot."
		}
	}
	return "Started " + a.Name + " in Cot."
}

func (s *Service) slackAPI() string {
	if s.SlackAPI != "" {
		return strings.TrimSuffix(s.SlackAPI, "/")
	}
	return "https://slack.com/api"
}

var hookClient = &http.Client{Timeout: 15 * time.Second}

// slackPost sends a message to Slack. A failure is only logged: the run has
// started either way.
func (s *Service) slackPost(ctx context.Context, url, token string, msg map[string]any) {
	b, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := hookClient.Do(req)
	if err != nil {
		s.Log.Warn("slack reply", "err", err)
		return
	}
	defer res.Body.Close()
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	// chat.postMessage answers JSON; response URLs answer "ok".
	if res.StatusCode != http.StatusOK || (json.Unmarshal(raw, &out) == nil && !out.OK && out.Error != "") {
		s.Log.Warn("slack reply", "status", res.StatusCode, "err", out.Error)
	}
}
