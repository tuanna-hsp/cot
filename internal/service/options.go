package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// learnTTL bounds learning an agent's options; the first sandbox of an
// environment may have to build it and install the agent.
const learnTTL = 5 * time.Minute

// LearnHarnessOptions finds out which models, modes etc. an agent offers the
// actor before their first session with it, so that the new session page can
// offer them. It starts the agent without a prompt in a sandbox of its own,
// in the background, and removes the sandbox afterwards. It does nothing if
// the options are known or being learned, and never stops another sandbox to
// make room.
func (s *Service) LearnHarnessOptions(ctx context.Context, actor *store.User, harnessID, environment string) error {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return err
	}
	h, err := s.agentHarness(harnessID)
	if err != nil {
		return err
	}
	if err := s.checkSignedIn(ctx, actor, h); err != nil {
		return err
	}
	if environment == "" {
		environment = DefaultEnvironment
	}
	if _, err := s.Store.GetEnvironmentByName(ctx, environment); err != nil {
		return fmt.Errorf("environment %q: %w", environment, err)
	}
	if known, err := s.Store.ListHarnessOptions(ctx, actor.ID); err != nil {
		return err
	} else if _, ok := known[h.ID]; ok {
		return nil
	}
	key := actor.ID + "/" + h.ID
	l := s.state()
	l.mu.Lock()
	if l.learning[key] {
		l.mu.Unlock()
		return nil
	}
	l.learning[key] = true
	l.mu.Unlock()
	go func() {
		defer func() {
			l.mu.Lock()
			delete(l.learning, key)
			l.mu.Unlock()
		}()
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), learnTTL)
		defer cancel()
		if err := s.learnOptions(bg, actor, h, environment); err != nil && !errors.Is(err, store.ErrQuota) {
			s.Log.Warn("learn agent options", "user", actor.ID, "harness", h.ID, "err", err)
		}
	}()
	return nil
}

// checkSignedIn is checkConnected, and also wants directory logins: without
// one the agent cannot say what the account may use.
func (s *Service) checkSignedIn(ctx context.Context, actor *store.User, h harness.Harness) error {
	if err := s.checkConnected(ctx, actor, h); err != nil || !h.UsesDir() {
		return err
	}
	conns, err := s.Store.ListAuthConnections(ctx, actor.ID)
	if err != nil {
		return err
	}
	for _, c := range conns {
		if c.HarnessID == h.ID {
			return nil
		}
	}
	return invalid("%s is not signed in; sign in under Settings → Credentials first", h.DisplayName)
}

func (s *Service) learnOptions(ctx context.Context, actor *store.User, h harness.Harness, environment string) error {
	// newSandbox refuses with ErrQuota when every slot is taken.
	x, err := s.newSandbox(ctx, actor, CloneReq{Environment: environment, Agent: h.ID, managed: true})
	if err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	defer func() {
		// Writes back a directory login the agent may have refreshed.
		_ = s.Runner.StopSandbox(bg, x.DriverRef, actor.ID, s.dirHarnesses())
		s.discardSandbox(bg, x)
	}()
	if err := s.provision(ctx, actor, x, h.ID, func(string) {}); err != nil {
		return err
	}
	if x, err = s.Store.GetSandboxByID(ctx, x.ID); err != nil {
		return err
	}
	if err := s.ensureAgent(ctx, x, h, func(string) {}); err != nil {
		return err
	}
	ref := "options-" + ident.Random(4)
	req := proto.StartSessionReq{ID: ref, Harness: h.ID, Command: h.ACPCommand, Env: s.sandboxEnv(ctx, actor, x), Cwd: "/home/dev", UID: 1000}
	if h.KeyEnv != "" && req.Env[h.KeyEnv] != "" {
		req.AuthMethod = h.KeyMethod
	}
	if err := s.agentDo(ctx, x, "POST", "/v1/sessions", req, nil); err != nil {
		return err
	}
	defer func() { _ = s.agentDo(bg, x, "POST", "/v1/sessions/"+ref+"/stop", nil, nil) }()
	p, err := s.awaitStart(ctx, x, ref)
	if err != nil {
		return err
	}
	// Stored even when empty, so that the page stops waiting for options.
	return s.Store.SetHarnessOptions(ctx, actor.ID, h.ID, store.HarnessOptions{Config: p.Config, Modes: p.Modes})
}

// awaitStart follows an agent session's events until it has started.
func (s *Service) awaitStart(ctx context.Context, x *store.Sandbox, ref string) (*proto.SessionStartedPayload, error) {
	token, err := s.Store.SandboxAgentToken(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://agent/v1/sessions/"+ref+"/events?after=0", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := s.agentClient(x.DriverRef).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &agentError{Code: res.StatusCode, Msg: "events"}
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var notice string
	for sc.Scan() {
		var ev proto.Event
		if line := bytes.TrimSpace(sc.Bytes()); len(line) == 0 || json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Kind {
		case proto.KindSessionStarted:
			var p proto.SessionStartedPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return nil, err
			}
			if string(p.Config) == "null" {
				p.Config = nil
			}
			if string(p.Modes) == "null" {
				p.Modes = nil
			}
			return &p, nil
		case proto.KindSystemNotice:
			var t proto.TextPayload
			if json.Unmarshal(ev.Payload, &t) == nil {
				notice = t.Text
			}
		case proto.KindSessionEnded:
			return nil, fmt.Errorf("the agent ended before it started: %s", notice)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the agent's events ended before it started")
}
