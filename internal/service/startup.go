package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Startup scripts (FR-1.3) start what a project needs, such as its database.
// They run before the agent does, each time the session's sandbox has booted:
// nothing that ran before a pause is still there after it.

const (
	maxStartupScript  = 64 << 10
	maxStartupTimeout = 30 * time.Minute
)

// StartupReq is an environment's startup script. An empty one is none.
type StartupReq struct {
	Script  string `json:"script"`
	Timeout int    `json:"timeout"` // seconds, 0 = 5 minutes
}

// SetStartup changes an environment's startup script. It needs no edit lock or
// snapshot: the script is not part of the environment's disk.
func (s *Service) SetStartup(ctx context.Context, actor *store.User, name string, req StartupReq) (*store.Environment, error) {
	t, err := s.editableEnvironment(ctx, actor, name)
	if err != nil {
		return nil, err
	}
	script := strings.TrimSpace(strings.ReplaceAll(req.Script, "\r\n", "\n"))
	if len(script) > maxStartupScript || strings.ContainsRune(script, 0) || !utf8.ValidString(script) {
		return nil, invalid("the startup script must be text of at most %d KB", maxStartupScript>>10)
	}
	if req.Timeout == 0 {
		req.Timeout = 300
	}
	if req.Timeout < 1 || req.Timeout > int(maxStartupTimeout.Seconds()) {
		return nil, invalid("the time limit must be between 1 second and %d minutes", int(maxStartupTimeout.Minutes()))
	}
	if err := s.Store.SetEnvironmentStartup(ctx, t.ID, script, req.Timeout); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "environment.startup", "environment", name, map[string]any{"set": script != "", "timeout": req.Timeout})
	return s.Store.GetEnvironment(ctx, t.ID)
}

// /dev/shm is emptied when the sandbox stops, so a mark there means "already
// done since the last boot". The log goes to disk: programs that the script
// leaves running keep writing to it.
const startupDir = "/dev/shm/cot-startup"
const startupLog = "/tmp/cot-startup.log"

const startupDoneScript = `[ -e "$1/done" ]`

// startupScript runs the script on stdin with time limit $2 in directory $3.
const startupScript = `dir=$1 limit=$2 log=$4
mkdir -p "$dir" || exit 1
# Left over from a start that was stopped halfway.
[ ! -s "$dir/pid" ] || kill -TERM -- "-$(cat "$dir/pid")" 2>/dev/null
cat >"$dir/script"
cd "$3" 2>/dev/null || cd
# Docker may still be starting.
if grep -q docker "$dir/script" && command -v docker >/dev/null && [ -d /run/systemd/system ]; then
  n=0; while [ $n -lt 30 ] && ! docker info >/dev/null 2>&1; do n=$((n+1)); sleep 1; done
fi
shell=sh; ! command -v bash >/dev/null || shell=bash
timeout -k 10 "$limit" "$shell" -l "$dir/script" >"$log" 2>&1 </dev/null &
echo $! >"$dir/pid"
wait $!; code=$?
rm -f "$dir/pid"; : >"$dir/done"
[ $code = 0 ] || tail -c 1500 "$log"
exit $code`

// runStartup runs the startup script of the sandbox's environment, if it has not
// run since the sandbox booted. A failing script is reported, but the session
// goes on: the agent may be able to fix it.
func (s *Service) runStartup(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) error {
	if x.EnvironmentID == "" {
		return nil
	}
	t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || t.StartupScript == "" {
		return err
	}
	sh := func(script string, args ...string) []string {
		return append([]string{"sh", "-c", script, "sh"}, args...)
	}
	done, err := s.Runner.Exec(ctx, x.DriverRef, runner.ExecReq{Command: sh(startupDoneScript, startupDir), UID: 1000, Cwd: home})
	if err != nil {
		return err
	}
	if done.Exit == 0 {
		return nil
	}
	s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: "Running the startup script…", Level: "info"})
	env := s.sandboxEnv(ctx, owner, x)
	env["COT_FIRST_START"] = "0"
	if e.AgentRef == "" {
		env["COT_FIRST_START"] = "1"
	}
	// A little longer than the script's own limit, which ends it cleanly.
	rctx, cancel := context.WithTimeout(ctx, time.Duration(t.StartupTimeout)*time.Second+time.Minute)
	defer cancel()
	res, err := s.Runner.Exec(rctx, x.DriverRef, runner.ExecReq{
		Command: sh(startupScript, startupDir, strconv.Itoa(t.StartupTimeout), e.Cwd, startupLog), UID: 1000, Cwd: home, Env: env, Stdin: t.StartupScript + "\n"})
	if ctx.Err() != nil {
		return ctx.Err() // stopped by the user
	}
	why := ""
	switch {
	case err != nil:
		s.Log.Warn("startup script", "session", e.ID, "err", err)
		why = "could not be run"
	case res.Exit == 124 || res.Exit == 137:
		why = fmt.Sprintf("did not finish within %s and was stopped", time.Duration(t.StartupTimeout)*time.Second)
	case res.Exit != 0:
		why = fmt.Sprintf("failed with exit code %d", res.Exit)
	default:
		return nil
	}
	text := "The startup script " + why + ". The session continues without it. Full output: " + startupLog
	if out := strings.TrimSpace(strings.ToValidUTF8(res.Stdout, "")); out != "" {
		text += "\n\n" + s.redact(env, out)
	}
	s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: text, Level: "warn"})
	return nil
}
