package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

func mac(secret, msg string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// waitRun waits for an automation's run count to reach n and returns the
// newest.
func waitRun(t *testing.T, e *env, id string, n int) *store.AutomationRun {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if runs, _ := e.svc.Store.ListAutomationRuns(context.Background(), id, 50); len(runs) >= n {
			return runs[0]
		}
	}
	t.Fatalf("no run %d", n)
	return nil
}

// firstMessage returns the text of a session's first message, queued or
// sent.
func firstMessage(t *testing.T, e *env, sessionID string) string {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if s, err := e.svc.Store.GetSession(context.Background(), sessionID); err == nil && len(s.Queue) > 0 {
			return s.Queue[0].Text
		}
		all, _ := e.svc.Store.ListSessionEvents(context.Background(), sessionID, 0, 0)
		for _, ev := range all {
			if ev.Kind == proto.KindUserMessage {
				return string(ev.Payload)
			}
		}
	}
	t.Fatal("no first message")
	return ""
}

func TestGitHubTrigger(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	e.svc.HooksURL = func() string { return "https://cot.example.ts.net:8443/" }
	req := AutomationReq{Name: "Answer", Trigger: TriggerGitHub, Enabled: true,
		GitHub: &GitHubTrigger{Events: []string{"issue_comment.created", "push"}, Phrase: "@cot", Branch: "main"},
		// A path in the environment, so that the run needs no GitHub login.
		Spec: AutomationSpec{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "Answer the comment", Repos: []RepoPick{{Path: "/home/dev/app"}}}}
	for what, mod := range map[string]func(r *AutomationReq){
		"no events":   func(r *AutomationReq) { r.GitHub = &GitHubTrigger{} },
		"no such one": func(r *AutomationReq) { r.GitHub = &GitHubTrigger{Events: []string{"star.created"}} },
		"bad repo":    func(r *AutomationReq) { r.GitHub = &GitHubTrigger{Events: []string{"push"}, Repo: "a/b/c"} },
		"no trigger":  func(r *AutomationReq) { r.Trigger = "email" },
	} {
		r := req
		mod(&r)
		if _, err := e.svc.CreateAutomation(ctx, e.alice, r); err == nil {
			t.Errorf("%s: created", what)
		}
	}
	a, err := e.svc.CreateAutomation(ctx, e.alice, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Hook == nil || !a.Hook.HasSecret || a.NextRunAt != "" || a.Schedule != "" ||
		!strings.HasPrefix(a.Hook.URL, "https://cot.example.ts.net:8443/hooks/h") {
		t.Fatalf("%+v %+v", a.Automation, a.Hook)
	}
	if _, err := e.svc.GetHookSecret(ctx, e.bob, a.ID, false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob read the secret: %v", err)
	}
	sec, err := e.svc.GetHookSecret(ctx, e.alice, a.ID, false)
	if err != nil || len(sec.Secret) < 20 {
		t.Fatalf("%+v %v", sec, err)
	}
	hookID := strings.TrimPrefix(a.Hook.URL, "https://cot.example.ts.net:8443/hooks/")
	// Saving again keeps the URL and the secret.
	if b, _ := e.svc.UpdateAutomation(ctx, e.alice, a.ID, req); b.Hook.URL != a.Hook.URL {
		t.Fatal("saving changed the URL")
	}
	if s2, _ := e.svc.GetHookSecret(ctx, e.alice, a.ID, false); s2.Secret != sec.Secret {
		t.Fatal("saving changed the secret")
	}

	n := 0
	send := func(secret, event, delivery string, payload any) HookReply {
		b, _ := json.Marshal(payload)
		h := http.Header{}
		h.Set("X-GitHub-Event", event)
		h.Set("X-GitHub-Delivery", delivery)
		h.Set("X-Hub-Signature-256", "sha256="+mac(secret, string(b)))
		return e.svc.Hook(ctx, hookID, h, b)
	}
	comment := func(assoc, body string) map[string]any {
		return map[string]any{"action": "created", "repository": map[string]any{"full_name": "alice/app"},
			"sender":  map[string]any{"login": "carol", "type": "User"},
			"issue":   map[string]any{"number": 7, "title": "Crash on start", "pull_request": map[string]any{}},
			"comment": map[string]any{"body": body, "html_url": "https://github.com/alice/app/pull/7#c1", "author_association": assoc, "user": map[string]any{"login": "carol"}}}
	}
	if r := e.svc.Hook(ctx, "hnope", http.Header{}, nil); r.Status != http.StatusNotFound {
		t.Fatalf("unknown hook: %+v", r)
	}
	if r := send("wrong", "issue_comment", "d0", comment("OWNER", "@cot why?")); r.Status != http.StatusUnauthorized {
		t.Fatalf("bad signature: %+v", r)
	}
	if r := send(sec.Secret, "ping", "d1", map[string]any{}); r.Status != http.StatusOK {
		t.Fatalf("ping: %+v", r)
	}
	for what, p := range map[string]map[string]any{
		"stranger":  comment("NONE", "@cot do it"),
		"no phrase": comment("MEMBER", "looks good"),
		"bot": func() map[string]any {
			c := comment("MEMBER", "@cot")
			c["sender"] = map[string]any{"type": "Bot"}
			return c
		}(),
		"other kind": {"action": "edited"},
	} {
		if r := send(sec.Secret, "issue_comment", "d-"+what, p); r.Status != http.StatusAccepted || !strings.Contains(r.Body.(map[string]string)["message"], "ignored") {
			t.Errorf("%s: %+v", what, r)
		}
	}
	if runs, _ := e.svc.Store.ListAutomationRuns(ctx, a.ID, 10); len(runs) != 0 {
		t.Fatalf("ignored events ran: %+v", runs)
	}

	if r := send(sec.Secret, "issue_comment", "d2", comment("COLLABORATOR", "@cot please fix this")); r.Status != http.StatusAccepted {
		t.Fatalf("comment: %+v", r)
	}
	n++
	run := waitRun(t, e, a.ID, n)
	if run.Trigger != TriggerGitHub || run.SessionID == "" || run.Detail != "Comment on #7 by carol" {
		t.Fatalf("run %+v", run)
	}
	msg := firstMessage(t, e, run.SessionID)
	for _, want := range []string{"Answer the comment", "Repository: alice/app", "@cot please fix this", "Comment on pull request: #7 Crash on start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the first message lacks %q: %s", want, msg)
		}
	}
	// GitHub retries a delivery it thinks failed.
	if r := send(sec.Secret, "issue_comment", "d2", comment("COLLABORATOR", "@cot please fix this")); r.Status != http.StatusOK {
		t.Fatalf("retry: %+v", r)
	}
	time.Sleep(50 * time.Millisecond)
	if runs, _ := e.svc.Store.ListAutomationRuns(ctx, a.ID, 10); len(runs) != n {
		t.Fatalf("the retry ran again: %d runs", len(runs))
	}

	// A new secret: the old one no longer works.
	rot, err := e.svc.GetHookSecret(ctx, e.alice, a.ID, true)
	if err != nil || rot.Secret == sec.Secret {
		t.Fatal(err)
	}
	if r := send(sec.Secret, "ping", "d3", map[string]any{}); r.Status != http.StatusUnauthorized {
		t.Fatalf("old secret: %+v", r)
	}

	// Paused: nothing starts.
	req.Enabled = false
	if _, err := e.svc.UpdateAutomation(ctx, e.alice, a.ID, req); err != nil {
		t.Fatal(err)
	}
	if r := send(rot.Secret, "push", "d4", map[string]any{"ref": "refs/heads/main", "repository": map[string]any{"full_name": "alice/app"}, "sender": map[string]any{"login": "alice"}}); !strings.Contains(r.Body.(map[string]string)["message"], "paused") {
		t.Fatalf("paused: %+v", r)
	}

	// Back to a schedule: the hook is gone.
	req.Trigger, req.Schedule, req.Timezone = TriggerSchedule, "0 3 * * *", "UTC"
	if s, err := e.svc.UpdateAutomation(ctx, e.alice, a.ID, req); err != nil || s.Hook != nil {
		t.Fatalf("%+v %v", s, err)
	}
	if r := send(rot.Secret, "ping", "d5", map[string]any{}); r.Status != http.StatusNotFound {
		t.Fatalf("hook after schedule: %+v", r)
	}
}

func TestMatchGitHub(t *testing.T) {
	repo := map[string]any{"full_name": "alice/app"}
	user := map[string]any{"login": "carol", "type": "User"}
	pr := map[string]any{"number": 3, "title": "Fix", "body": "Please review", "author_association": "MEMBER", "user": user,
		"head": map[string]any{"ref": "fix-1", "repo": repo}, "base": map[string]any{"ref": "main"}}
	for _, c := range []struct {
		name, kind string
		trig       GitHubTrigger
		payload    map[string]any
		detail     string // empty: ignored
		branch     string
	}{
		{"pr opened", "pull_request", GitHubTrigger{Events: []string{"pull_request.opened"}},
			map[string]any{"action": "opened", "repository": repo, "sender": user, "pull_request": pr}, "Pull request #3 opened by carol", "fix-1"},
		{"pr from fork", "pull_request", GitHubTrigger{Events: []string{"pull_request.opened"}},
			map[string]any{"action": "opened", "repository": repo, "sender": user, "pull_request": func() map[string]any {
				x := map[string]any{}
				for k, v := range pr {
					x[k] = v
				}
				x["head"] = map[string]any{"ref": "main", "repo": map[string]any{"full_name": "mallory/app"}}
				return x
			}()}, "Pull request #3 opened by carol", ""},
		{"other repo", "pull_request", GitHubTrigger{Events: []string{"pull_request.opened"}, Repo: "alice/web"},
			map[string]any{"action": "opened", "repository": repo, "sender": user, "pull_request": pr}, "", ""},
		{"label", "issues", GitHubTrigger{Events: []string{"issues.labeled"}, Label: "cot"},
			map[string]any{"action": "labeled", "repository": repo, "sender": user, "label": map[string]any{"name": "Cot"}, "issue": map[string]any{"number": 9, "user": user}}, "Issue #9 labeled Cot by carol", ""},
		{"other label", "issues", GitHubTrigger{Events: []string{"issues.labeled"}, Label: "cot"},
			map[string]any{"action": "labeled", "repository": repo, "sender": user, "label": map[string]any{"name": "bug"}, "issue": map[string]any{"number": 9}}, "", ""},
		{"push", "push", GitHubTrigger{Events: []string{"push"}, Branch: "main"},
			map[string]any{"ref": "refs/heads/main", "repository": repo, "sender": user}, "Push to main by carol", "main"},
		{"push elsewhere", "push", GitHubTrigger{Events: []string{"push"}, Branch: "main"},
			map[string]any{"ref": "refs/heads/dev", "repository": repo, "sender": user}, "", ""},
		{"tag", "push", GitHubTrigger{Events: []string{"push"}},
			map[string]any{"ref": "refs/tags/v1", "repository": repo, "sender": user}, "", ""},
		{"ci failed", "workflow_run", GitHubTrigger{Events: []string{"workflow_run.failed"}},
			map[string]any{"action": "completed", "repository": repo, "sender": user, "workflow_run": map[string]any{"name": "CI", "conclusion": "failure", "head_branch": "fix-1", "head_repository": repo}}, "Workflow CI failed on fix-1", "fix-1"},
		{"ci passed", "workflow_run", GitHubTrigger{Events: []string{"workflow_run.failed"}},
			map[string]any{"action": "completed", "repository": repo, "sender": user, "workflow_run": map[string]any{"name": "CI", "conclusion": "success", "head_branch": "fix-1", "head_repository": repo}}, "", ""},
		{"ci of a fork", "workflow_run", GitHubTrigger{Events: []string{"workflow_run.failed"}},
			map[string]any{"action": "completed", "repository": repo, "sender": user, "workflow_run": map[string]any{"name": "CI", "conclusion": "failure", "head_branch": "x", "head_repository": map[string]any{"full_name": "mallory/app"}}}, "", ""},
	} {
		b, _ := json.Marshal(c.payload)
		var p ghPayload
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		ev, why := matchGitHub(&c.trig, c.kind, &p)
		switch {
		case c.detail == "" && ev != nil:
			t.Errorf("%s: started %q", c.name, ev.Detail)
		case c.detail != "" && ev == nil:
			t.Errorf("%s: ignored: %s", c.name, why)
		case ev != nil && (ev.Detail != c.detail || ev.Repo.Repo != "alice/app" || ev.Repo.Branch != c.branch):
			t.Errorf("%s: %+v %+v", c.name, ev, ev.Repo)
		}
	}
}

func TestSlackTrigger(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	e.svc.PublicURL = func() string { return "https://cot.example.ts.net" }
	var mu sync.Mutex
	var posted []map[string]any
	var auth string
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		posted, auth = append(posted, m), r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slack.Close()
	e.svc.SlackAPI = slack.URL

	req := AutomationReq{Name: "Helper", Trigger: TriggerSlack, Enabled: true, Slack: &SlackTrigger{Users: []string{"UALICE"}},
		Spec: AutomationSpec{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "Do what the message asks", Repos: []RepoPick{{Path: "/home/dev/app"}}}}
	for what, mod := range map[string]func(r *AutomationReq){
		"no signing secret": func(r *AutomationReq) {},
		"bad token":         func(r *AutomationReq) { r.SlackSigningSecret, r.SlackBotToken = "s", "xoxp-1" },
		"bad user":          func(r *AutomationReq) { r.SlackSigningSecret, r.Slack = "s", &SlackTrigger{Users: []string{"alice"}} },
	} {
		r := req
		mod(&r)
		if _, err := e.svc.CreateAutomation(ctx, e.alice, r); err == nil {
			t.Errorf("%s: created", what)
		}
	}
	req.SlackSigningSecret, req.SlackBotToken = "signing", "xoxb-token"
	a, err := e.svc.CreateAutomation(ctx, e.alice, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Hook == nil || !a.Hook.HasSecret || !a.Hook.HasBotToken || a.Hook.URL != "" {
		t.Fatalf("%+v", a.Hook)
	}
	if _, err := e.svc.GetHookSecret(ctx, e.alice, a.ID, false); err == nil {
		t.Fatal("showed Slack's secret")
	}
	stored, _ := e.svc.Store.GetAutomation(ctx, a.ID)
	if strings.Contains(string(stored.HookSecrets), "xoxb") || strings.Contains(string(stored.TriggerConfig), "signing") {
		t.Fatal("secrets stored in the clear")
	}
	// Saving without the secrets keeps them.
	req.SlackSigningSecret, req.SlackBotToken = "", ""
	if b, err := e.svc.UpdateAutomation(ctx, e.alice, a.ID, req); err != nil || !b.Hook.HasBotToken {
		t.Fatalf("%+v %v", b, err)
	}

	send := func(secret string, at time.Time, contentType string, body string) HookReply {
		ts := strconv.FormatInt(at.Unix(), 10)
		h := http.Header{}
		h.Set("Content-Type", contentType)
		h.Set("X-Slack-Request-Timestamp", ts)
		h.Set("X-Slack-Signature", "v0="+mac(secret, "v0:"+ts+":"+body))
		return e.svc.Hook(ctx, stored.HookID, h, []byte(body))
	}
	if r := send("signing", time.Now(), "application/json", `{"type":"url_verification","challenge":"c123"}`); r.Body.(map[string]string)["challenge"] != "c123" {
		t.Fatalf("challenge: %+v", r)
	}
	if r := send("wrong", time.Now(), "application/json", `{"type":"url_verification","challenge":"c"}`); r.Status != http.StatusUnauthorized {
		t.Fatalf("bad signature: %+v", r)
	}
	if r := send("signing", time.Now().Add(-time.Hour), "application/json", `{"type":"url_verification","challenge":"c"}`); r.Status != http.StatusUnauthorized {
		t.Fatalf("replayed: %+v", r)
	}
	mention := func(user, id string) string {
		return `{"type":"event_callback","event_id":"` + id + `","event":{"type":"app_mention","user":"` + user +
			`","text":"<@UCOT> fix the &lt;login&gt; bug","channel":"CDEV","ts":"171.5"}}`
	}
	if r := send("signing", time.Now(), "application/json", mention("UMALLORY", "E1")); !strings.Contains(r.Body.(map[string]string)["message"], "ignored") {
		t.Fatalf("other user: %+v", r)
	}
	if r := send("signing", time.Now(), "application/json", mention("UALICE", "E2")); r.Status != http.StatusAccepted {
		t.Fatalf("mention: %+v", r)
	}
	run := waitRun(t, e, a.ID, 1)
	if run.SessionID == "" || run.Trigger != TriggerSlack {
		t.Fatalf("run %+v", run)
	}
	if msg := firstMessage(t, e, run.SessionID); !strings.Contains(msg, "fix the <login> bug") || !strings.Contains(msg, "Do what the message asks") {
		t.Fatalf("first message %s", msg)
	}
	// The reply goes to the thread, with a link to the session.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		n := len(posted)
		mu.Unlock()
		if n > 0 {
			break
		}
	}
	mu.Lock()
	if len(posted) != 1 || posted[0]["thread_ts"] != "171.5" || posted[0]["channel"] != "CDEV" || auth != "Bearer xoxb-token" ||
		!strings.Contains(posted[0]["text"].(string), "https://cot.example.ts.net/sessions/"+run.SessionID) {
		t.Fatalf("reply %+v %q", posted, auth)
	}
	mu.Unlock()
	if r := send("signing", time.Now(), "application/json", mention("UALICE", "E2")); r.Status != http.StatusOK {
		t.Fatalf("retry: %+v", r)
	}

	// A slash command answers at once, to the person only.
	r := send("signing", time.Now(), "application/x-www-form-urlencoded", "command=%2Fcot&text=hi&user_id=UMALLORY&channel_id=CDEV&trigger_id=T1")
	if m := r.Body.(map[string]string); r.Status != http.StatusOK || m["response_type"] != "ephemeral" || !strings.Contains(m["text"], "may not") {
		t.Fatalf("slash command of another: %+v", r)
	}
	r = send("signing", time.Now(), "application/x-www-form-urlencoded", "command=%2Fcot&text=hi&user_id=UALICE&channel_id=CDEV&trigger_id=T2")
	if m := r.Body.(map[string]string); !strings.HasPrefix(m["text"], "Starting Helper") {
		t.Fatalf("slash command: %+v", r)
	}
	waitRun(t, e, a.ID, 2)
}
