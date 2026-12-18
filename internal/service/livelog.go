package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// KindSetupOutput is an ephemeral hub event with the last lines that the setup
// or startup script printed, so that a long wait shows what is going on.
const KindSetupOutput = "session.setup_output"

type liveKey struct{}

// withLive makes the session's progress watchers publish to it.
func withLive(ctx context.Context, f func(string)) context.Context {
	return context.WithValue(ctx, liveKey{}, f)
}

func (s *Service) publishSetupOutput(sessionID, text string) {
	b, _ := json.Marshal(map[string]string{"text": text})
	s.publish(sessionID, &store.SessionEvent{Kind: KindSetupOutput, Payload: b, TS: time.Now().UTC().Format(time.RFC3339Nano)})
}

// followLog sends the last lines of a log in the sandbox to live every few
// seconds, until the returned stop is called. redact hides secrets.
func (s *Service) followLog(ctx context.Context, ref string, uid uint32, path string, live func(string), redact func(string) string) (stop func()) {
	if live == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			res, err := s.Runner.Exec(ctx, ref, runner.ExecReq{Command: []string{"tail", "-n", "5", "-c", "1000", path}, UID: uid})
			if err != nil || res.Exit != 0 {
				continue
			}
			out := redact(strings.TrimSpace(strings.ToValidUTF8(res.Stdout, "")))
			if out != "" && out != last {
				last = out
				live(out)
			}
		}
	}()
	return func() { cancel(); <-done }
}
