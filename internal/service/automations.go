package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // time zones also on hosts without them

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/cron"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/store"
)

// An automation starts a session on a schedule, as its owner, with a task as
// the first message. Each run is a normal session: it appears in the owner's
// list, waits for them if the agent asks for permission, and they can take
// over at any time. Only the owner sees or changes an automation.

const (
	maxAutomations = 20 // per user
	minRunGap      = 5 * time.Minute
	runsShown      = 5
	// A run more than this late, because cotd was not running, is skipped.
	lateRun = 10 * time.Minute
)

// AutomationSpec is what each run's session starts with.
type AutomationSpec struct {
	Environment string            `json:"environment"`
	Harness     string            `json:"harness"`
	Repos       []RepoPick        `json:"repos,omitempty"`
	ModeID      string            `json:"mode_id,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
	Prompt      string            `json:"prompt"`
}

// AutomationReq creates or changes an automation.
type AutomationReq struct {
	Name     string         `json:"name"`
	Trigger  string         `json:"trigger"`  // schedule (default), github or slack
	Schedule string         `json:"schedule"` // for schedule
	Timezone string         `json:"timezone"`
	GitHub   *GitHubTrigger `json:"github,omitempty"`
	Slack    *SlackTrigger  `json:"slack,omitempty"`
	// Slack's secrets: empty keeps the saved ones.
	SlackSigningSecret string         `json:"slack_signing_secret,omitempty"`
	SlackBotToken      string         `json:"slack_bot_token,omitempty"`
	Enabled            bool           `json:"enabled"`
	Spec               AutomationSpec `json:"spec"`
}

// AutomationView is an automation with its latest runs.
type AutomationView struct {
	*store.Automation
	Hook *HookView `json:"hook,omitempty"`
	Runs []RunView `json:"runs"`
}

// RunView is a run and, if its session is still there, its status.
type RunView struct {
	*store.AutomationRun
	SessionStatus string `json:"session_status,omitempty"`
}

// SchedulePreview says when a schedule runs next.
type SchedulePreview struct {
	Next []string `json:"next"` // RFC 3339, in the time zone
}

func loadSchedule(expr, tz string) (*cron.Schedule, *time.Location, error) {
	if strings.TrimSpace(tz) == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, nil, invalid("%q is not a time zone; use a name such as Europe/Berlin", tz)
	}
	sched, err := cron.Parse(expr)
	if err != nil {
		return nil, nil, invalid("%v", err)
	}
	// Fires too close together would start a sandbox every minute.
	t := time.Now().In(loc)
	prev := time.Time{}
	for i := 0; i < 200; i++ {
		t = sched.Next(t)
		if t.IsZero() {
			break
		}
		if !prev.IsZero() && t.Sub(prev) < minRunGap {
			return nil, nil, invalid("an automation runs at most every %d minutes, such as */%d * * * *", int(minRunGap.Minutes()), int(minRunGap.Minutes()))
		}
		prev = t
	}
	if prev.IsZero() {
		return nil, nil, invalid("this schedule never runs")
	}
	return sched, loc, nil
}

// PreviewSchedule lists the next runs of a schedule.
func (s *Service) PreviewSchedule(ctx context.Context, actor *store.User, expr, tz string) (*SchedulePreview, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	sched, loc, err := loadSchedule(expr, tz)
	if err != nil {
		return nil, err
	}
	p := &SchedulePreview{Next: []string{}}
	for t := time.Now().In(loc); len(p.Next) < 3; {
		if t = sched.Next(t); t.IsZero() {
			break
		}
		p.Next = append(p.Next, t.Format(time.RFC3339))
	}
	return p, nil
}

func nextRun(a *store.Automation, after time.Time) string {
	if a.Trigger != "" && a.Trigger != TriggerSchedule {
		return ""
	}
	sched, loc, err := loadSchedule(a.Schedule, a.Timezone)
	if err != nil || !a.Enabled {
		return ""
	}
	t := sched.Next(after.In(loc))
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ownAutomation returns one of the actor's automations; others' are missing.
func (s *Service) ownAutomation(ctx context.Context, actor *store.User, id string) (*store.Automation, error) {
	if actor == nil {
		return nil, authz.Can(nil, authz.SandboxControl, authz.Resource{})
	}
	a, err := s.Store.GetAutomation(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.OwnerID != actor.ID {
		return nil, store.ErrNotFound
	}
	if err := authz.Can(actor, authz.SandboxControl, authz.Resource{Owner: a.OwnerID}); err != nil {
		return nil, err
	}
	return a, nil
}

// checkAutomation checks a request as far as can be done before a run.
func (s *Service) checkAutomation(ctx context.Context, actor *store.User, req *AutomationReq) error {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 || strings.ContainsAny(req.Name, "\r\n") {
		return invalid("give the automation a name of up to 100 characters, such as Nightly dependency update")
	}
	if err := checkTrigger(req); err != nil {
		return err
	}
	sp := &req.Spec
	var err error
	if sp.Prompt, err = checkMessage(sp.Prompt, nil); err != nil {
		return err
	}
	if strings.TrimSpace(sp.Prompt) == "" {
		return invalid("write the task that the agent gets at each run")
	}
	h, err := s.agentHarness(sp.Harness)
	if err != nil {
		return err
	}
	t, err := s.Store.GetEnvironmentByName(ctx, sp.Environment)
	if err != nil {
		return invalid("there is no environment %q", sp.Environment)
	}
	if _, err := s.Store.GetSnapshot(ctx, t.ID, ""); err != nil {
		return invalid("%s has no snapshot yet; take one in Settings → Environments first", t.Name)
	}
	if err := s.checkInstalled(ctx, sp.Environment, "", h); err != nil {
		return err
	}
	if req.Enabled {
		if err := s.checkConnected(ctx, actor, h); err != nil {
			return err
		}
	}
	if len(sp.Config) > 20 {
		return invalid("too many options")
	}
	_, err = sessionRepos(sp.Repos)
	return err
}

// CreateAutomation adds an automation for the actor.
func (s *Service) CreateAutomation(ctx context.Context, actor *store.User, req AutomationReq) (*AutomationView, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := s.checkAutomation(ctx, actor, &req); err != nil {
		return nil, err
	}
	all, err := s.Store.ListAutomations(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	if len(all) >= maxAutomations {
		return nil, invalid("you have %d automations already; delete one first", maxAutomations)
	}
	a := &store.Automation{ID: "a" + ident.Random(8), OwnerID: actor.ID}
	return s.saveAutomation(ctx, actor, a, req, "automation.create")
}

// UpdateAutomation changes an automation; its next run follows the new
// schedule.
func (s *Service) UpdateAutomation(ctx context.Context, actor *store.User, id string, req AutomationReq) (*AutomationView, error) {
	a, err := s.ownAutomation(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if err := s.checkAutomation(ctx, actor, &req); err != nil {
		return nil, err
	}
	return s.saveAutomation(ctx, actor, a, req, "automation.update")
}

func (s *Service) saveAutomation(ctx context.Context, actor *store.User, a *store.Automation, req AutomationReq, action string) (*AutomationView, error) {
	spec, err := json.Marshal(req.Spec)
	if err != nil {
		return nil, err
	}
	tc, err := json.Marshal(triggerConfig{GitHub: req.GitHub, Slack: req.Slack})
	if err != nil {
		return nil, err
	}
	if err := s.saveHook(a, req); err != nil {
		return nil, err
	}
	a.Name, a.Schedule, a.Timezone, a.Enabled, a.Spec = req.Name, strings.TrimSpace(req.Schedule), req.Timezone, req.Enabled, spec
	a.Trigger, a.TriggerConfig = req.Trigger, tc
	if a.Timezone == "" {
		a.Timezone = "UTC"
	}
	a.NextRunAt = nextRun(a, time.Now())
	if err := s.Store.PutAutomation(ctx, a); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, action, "automation", a.ID, map[string]any{"trigger": a.Trigger, "schedule": a.Schedule, "enabled": a.Enabled, "harness": req.Spec.Harness})
	return s.automationView(ctx, a), nil
}

// DeleteAutomation removes an automation. Its runs' sessions stay.
func (s *Service) DeleteAutomation(ctx context.Context, actor *store.User, id string) error {
	if _, err := s.ownAutomation(ctx, actor, id); err != nil {
		return err
	}
	if err := s.Store.DeleteAutomation(ctx, id); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "automation.delete", "automation", id, nil)
	return nil
}

// ListAutomations lists the actor's automations with their latest runs.
func (s *Service) ListAutomations(ctx context.Context, actor *store.User) ([]*AutomationView, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	all, err := s.Store.ListAutomations(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := []*AutomationView{}
	for _, a := range all {
		out = append(out, s.automationView(ctx, a))
	}
	return out, nil
}

func (s *Service) automationView(ctx context.Context, a *store.Automation) *AutomationView {
	v := &AutomationView{Automation: a, Hook: s.hookView(a), Runs: []RunView{}}
	runs, err := s.Store.ListAutomationRuns(ctx, a.ID, runsShown)
	if err != nil {
		s.Log.Warn("list automation runs", "automation", a.ID, "err", err)
	}
	for _, r := range runs {
		rv := RunView{AutomationRun: r}
		if r.SessionID != "" {
			if e, err := s.Store.GetSession(ctx, r.SessionID); err == nil {
				rv.SessionStatus = e.Status
			}
		}
		v.Runs = append(v.Runs, rv)
	}
	return v
}

// RunAutomation starts a run now, whatever the schedule.
func (s *Service) RunAutomation(ctx context.Context, actor *store.User, id string) (*store.AutomationRun, error) {
	a, err := s.ownAutomation(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	return s.runAutomation(ctx, a, "manual", nil), nil
}

// RunDueAutomations starts the runs whose time has come. cotd calls it every
// minute. A run that is late because cotd was not running is recorded as
// skipped rather than started at an unexpected time.
func (s *Service) RunDueAutomations(ctx context.Context) {
	now := time.Now().UTC()
	due, err := s.Store.DueAutomations(ctx, now.Format(time.RFC3339))
	if err != nil {
		s.Log.Warn("list due automations", "err", err)
		return
	}
	for _, a := range due {
		at, _ := time.Parse(time.RFC3339, a.NextRunAt)
		// Claim the run first, so that it starts once however this ends.
		ok, err := s.Store.ClaimAutomationRun(ctx, a.ID, a.NextRunAt, nextRun(a, now))
		if err != nil || !ok {
			continue
		}
		if now.Sub(at) > lateRun {
			_ = s.Store.AddAutomationRun(ctx, &store.AutomationRun{AutomationID: a.ID, Trigger: "schedule",
				Error: "Skipped: Cot was not running at " + at.Format("2006-01-02 15:04 MST") + "."})
			continue
		}
		go s.runAutomation(context.WithoutCancel(ctx), a, "schedule", nil)
	}
}

// runAutomation starts a run. ev is the event that started it, if any.
func (s *Service) runAutomation(ctx context.Context, a *store.Automation, trigger string, ev *hookEvent) *store.AutomationRun {
	run := &store.AutomationRun{AutomationID: a.ID, Trigger: trigger}
	if ev != nil {
		run.Detail = ev.Detail
	}
	defer func() {
		if err := s.Store.AddAutomationRun(ctx, run); err != nil {
			s.Log.Warn("record automation run", "automation", a.ID, "err", err)
		}
		s.Audit.Record(ctx, a.OwnerID, "automation.run", "automation", a.ID, map[string]any{"trigger": trigger, "detail": run.Detail, "session": run.SessionID, "error": run.Error})
		if ev != nil && ev.reply != nil {
			ev.reply(ctx, run)
		}
	}()
	// Runs do not pile up behind ones that wait for their owner. Events may
	// come in bursts, such as several pull requests, so they may overlap a
	// little.
	limit := 1
	if ev != nil {
		limit = hookRunsAtOnce
	}
	if last, err := s.Store.ListAutomationRuns(ctx, a.ID, limit); err == nil && len(last) == limit {
		going := 0
		for _, r := range last {
			if r.SessionID == "" {
				continue
			}
			if e, err := s.Store.GetSession(ctx, r.SessionID); err == nil {
				switch e.Status {
				case store.SessionStarting, store.SessionRunning, store.SessionWaiting:
					going++
				}
			}
		}
		if going == limit {
			run.Error = "Skipped: the last run is still going. Open it to see whether it waits for you."
			if limit > 1 {
				run.Error = fmt.Sprintf("Skipped: the last %d runs are still going. Open them to see whether they wait for you.", limit)
			}
			return run
		}
	}
	owner, err := s.Store.GetUser(ctx, a.OwnerID)
	if err != nil {
		run.Error = "The owner of this automation is gone."
		return run
	}
	var sp AutomationSpec
	if err := json.Unmarshal(a.Spec, &sp); err != nil {
		run.Error = "The automation cannot be read: " + err.Error()
		return run
	}
	prompt, repos := sp.Prompt, sp.Repos
	if ev != nil {
		prompt += "\n\n---\n\n" + ev.Text
		if len(repos) == 0 && ev.Repo != nil {
			repos = []RepoPick{*ev.Repo}
		}
	}
	e, err := s.StartSession(ctx, owner, StartSessionReq{Environment: sp.Environment, Harness: sp.Harness, Title: a.Name,
		Repos: repos, ModeID: sp.ModeID, Config: sp.Config, Prompt: prompt})
	if err != nil {
		run.Error = strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
		if errors.Is(err, authz.ErrDenied) {
			run.Error = "Not allowed: " + run.Error
		}
		return run
	}
	run.SessionID = e.ID
	return run
}
