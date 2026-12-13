package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// loginTTL bounds a sign-in, so that a forgotten one does not keep its
// sandbox running.
const loginTTL = 10 * time.Minute

// LoginReq is the terminal of a sign-in.
type LoginReq struct {
	Width, Height int
	Resize        <-chan runner.WindowSize
}

// Login runs a harness's own sign-in in a temporary sandbox of the actor.
// Directory logins write straight to the vault; a token that the CLI prints is
// read from the terminal and saved. The sandbox is deleted afterwards.
func (s *Service) Login(ctx context.Context, actor *store.User, harnessID string, req LoginReq) (AttachFunc, error) {
	if err := authz.Can(actor, authz.SandboxCreate, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID}); err != nil {
		return nil, err
	}
	h, err := s.Harnesses.Get(harnessID)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if len(h.LoginCmd) == 0 {
		return nil, invalid("%s has no sign-in: %s", h.DisplayName, h.LoginHint)
	}
	envName, err := s.loginEnvironment(ctx, actor, h)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, stream io.ReadWriter) (int, error) {
		ctx, cancel := context.WithTimeout(ctx, loginTTL)
		defer cancel()
		say := func(format string, a ...any) {
			fmt.Fprintf(stream, "\x1b[2m"+strings.ReplaceAll(format, "\n", "\r\n")+"\x1b[0m", a...)
		}
		say("Starting a sandbox for the sign-in…\n")
		if err := s.freeSlot(ctx, actor, ""); err != nil {
			say("%s\n", err)
			return 1, nil
		}
		x, err := s.CreateSandbox(ctx, actor, CloneReq{Environment: envName, managed: true})
		if err != nil {
			say("Could not start a sandbox: %s\n", err)
			return 1, nil
		}
		bg := context.WithoutCancel(ctx)
		stopped := false
		stop := func() {
			if !stopped {
				// Writes copy_in_writeback logins back to the vault.
				_ = s.Runner.StopSandbox(bg, x.DriverRef, actor.ID, s.dirHarnesses())
				stopped = true
			}
		}
		defer func() {
			stop()
			s.discardSandbox(bg, x)
		}()

		envVars := map[string]string{}
		if h.UsesDir() && h.ConfigDirEnv != "" {
			envVars[h.ConfigDirEnv] = h.MountPath()
		}
		ar := attachReq(ShellReq{Width: req.Width, Height: req.Height}, envVars)
		// Where install-agents.sh may put the CLI, as for finding agents.
		ar.Command = append([]string{"sh", "-c", `PATH="$HOME/.local/bin:$PATH"; exec "$@"`, "sh"}, h.LoginCmd...)
		out := &screen{width: req.Width}
		if req.Resize != nil {
			resize := make(chan runner.WindowSize, 8)
			ar.Resize = resize
			go func() {
				defer close(resize)
				for {
					select {
					case <-ctx.Done():
						return
					case w, ok := <-req.Resize:
						if !ok {
							return
						}
						out.resize(w.Width)
						select {
						case resize <- w:
						default:
						}
					}
				}
			}()
		}
		tee := stream
		if h.Strategy == harness.EnvToken {
			tee = struct {
				io.Reader
				io.Writer
			}{stream, io.MultiWriter(stream, out)}
		}
		code, err := s.Runner.Attach(ctx, x.DriverRef, ar, tee)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			say("\nThe sign-in took longer than %d minutes and was stopped. Start it again.\n", int(loginTTL.Minutes()))
			return 1, nil
		}
		if ctx.Err() != nil {
			return 1, nil // the viewer left
		}
		if err != nil {
			s.Log.Warn("sign-in", "user", actor.ID, "harness", h.ID, "err", err)
		}
		// Incus says so in an error, a shell with exit code 127.
		if code == 127 || err != nil && strings.Contains(err.Error(), "Command not found") {
			say("\nThe environment %s does not have %s. Add it with Agents in Settings → Environments, take a snapshot, then sign in again.\n", envName, h.DisplayName)
			return 1, nil
		}
		switch {
		case h.Strategy == harness.EnvToken:
			tok := out.token(h.TokenPrefix)
			if tok == "" {
				say("\nNo %s token was printed, so nothing was saved. Start the sign-in again, or add a token yourself.\n", h.DisplayName)
				return 1, nil
			}
			if _, err := s.SetToken(bg, actor, h.ID, tok, ""); err != nil {
				say("\nThe token could not be saved: %s\n", err)
				return 1, nil
			}
		case h.UsesDir():
			stop()
			if !s.Runner.HasVaultFile(bg, actor.ID, h.ID, h.LoginFile) {
				say("\nThe sign-in did not finish, so you are not signed in to %s. Start it again.\n", h.DisplayName)
				return 1, nil
			}
			c := &store.AuthConnection{UserID: actor.ID, HarnessID: h.ID, Strategy: string(h.Strategy), Status: "unverified"}
			if err := s.Store.UpsertAuthConnection(bg, c); err != nil {
				say("\nThe sign-in could not be recorded: %s\n", err)
				return 1, nil
			}
			s.Audit.Record(bg, actor.ID, "auth.connect", "auth_connection", actor.ID+"/"+h.ID, map[string]any{"strategy": h.Strategy, "via": "sign-in"})
			s.reloadAgents(bg, actor, h.ID)
		}
		say("\nSigned in to %s. Your sessions use this login from now on.\n", h.DisplayName)
		return 0, nil
	}, nil
}

// loginEnvironment picks the environment whose newest snapshot is known to
// have the harness's CLI, the most recent one. Without one, it tries a
// snapshot from before Cot recorded agents.
func (s *Service) loginEnvironment(ctx context.Context, actor *store.User, h harness.Harness) (string, error) {
	envs, err := s.Store.ListEnvironments(ctx)
	if err != nil {
		return "", err
	}
	var known, unknown, knownAt, unknownAt string
	for _, t := range envs {
		if _, err := s.usableRunner(ctx, actor, t.OriginRunnerID); err != nil {
			continue
		}
		sn, err := s.Store.GetSnapshot(ctx, t.ID, "")
		if err != nil {
			continue
		}
		var ids []string
		switch {
		case len(sn.Agents) == 0 || json.Unmarshal(sn.Agents, &ids) != nil:
			if sn.CreatedAt > unknownAt {
				unknown, unknownAt = t.Name, sn.CreatedAt
			}
		case slices.Contains(ids, h.ID) && sn.CreatedAt > knownAt:
			known, knownAt = t.Name, sn.CreatedAt
		}
	}
	best := cmp.Or(known, unknown)
	if best == "" {
		return "", invalid("no environment has %s yet. Add it with Agents in Settings → Environments, then sign in again", h.DisplayName)
	}
	return best, nil
}

// screen keeps the recent output of a terminal, to find a token the CLI
// printed. It is held in memory only and never logged.
type screen struct {
	mu    sync.Mutex
	buf   []byte
	width int
}

const screenMax = 256 << 10

func (o *screen) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.buf = append(o.buf, p...)
	if len(o.buf) > screenMax {
		o.buf = append(o.buf[:0], o.buf[len(o.buf)-screenMax/2:]...)
	}
	return len(p), nil
}

func (o *screen) resize(w int) {
	o.mu.Lock()
	o.width = w
	o.mu.Unlock()
}

func (o *screen) token(prefix string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return findToken(o.buf, prefix, o.width)
}

var (
	tokenChars = regexp.MustCompile(`^[A-Za-z0-9_-]+`)
	// CSI sequences, OSC strings (links, titles) and other escapes.
	escapes = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-_]`)
)

// findToken returns the last token starting with prefix in terminal output.
// A token longer than the terminal is wide continues on the next line.
func findToken(out []byte, prefix string, width int) string {
	if prefix == "" {
		return ""
	}
	text := escapes.ReplaceAllStringFunc(string(out), func(e string) string {
		// Cursor-forward stands for spaces.
		if strings.HasSuffix(e, "C") && strings.HasPrefix(e, "\x1b[") {
			n, err := strconv.Atoi(e[2 : len(e)-1])
			if err != nil {
				n = 1
			}
			return strings.Repeat(" ", min(n, 500))
		}
		return ""
	})
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		at := strings.LastIndex(lines[i], prefix)
		if at < 0 {
			continue
		}
		piece := tokenChars.FindString(lines[i][at+len(prefix):])
		tok, line := prefix+piece, lines[i]
		// Wrapped: the piece fills the line to the edge.
		for j := i + 1; width > 0 && j < len(lines) && len([]rune(line)) >= width && strings.HasSuffix(line, piece); j++ {
			if piece = tokenChars.FindString(lines[j]); piece == "" {
				break
			}
			tok, line = tok+piece, lines[j]
		}
		if len(tok) >= len(prefix)+20 {
			return tok
		}
	}
	return ""
}
