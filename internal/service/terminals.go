package service

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// scrollback is how much output a session's terminal replays to a new viewer.
const scrollback = 256 << 10

// shell is the terminal of a session. It belongs to cotd and not to a browser
// tab, so that commands survive closing the page. It ends with its process or
// when the session is paused.
type shell struct {
	in     *io.PipeWriter
	resize chan runner.WindowSize
	cancel context.CancelFunc
	done   chan struct{}
	code   int // valid after done
	err    error

	mu      sync.Mutex
	out     []byte // the latest output
	viewers map[chan []byte]struct{}
}

// Write receives the output of the PTY.
func (h *shell) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p = bytes.Clone(p)
	h.out = append(h.out, p...)
	if n := len(h.out) - scrollback; n > 0 {
		// Cut at a line so that no escape sequence is cut in half.
		if i := bytes.IndexByte(h.out[n:], '\n'); i >= 0 {
			n += i + 1
		}
		h.out = bytes.Clone(h.out[n:])
	}
	for ch := range h.viewers {
		select {
		case ch <- p:
		default: // too slow: it reconnects and gets the latest output
			delete(h.viewers, ch)
			close(ch)
		}
	}
	return len(p), nil
}

// view connects stream until it closes or the shell ends. The first write is
// always the output so far, so that a terminal can tell it from new output.
func (h *shell) view(ctx context.Context, stream io.ReadWriter, req ShellReq) (int, error) {
	ch := make(chan []byte, 1024)
	h.mu.Lock()
	ch <- bytes.Clone(h.out)
	h.viewers[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.viewers, ch)
		h.mu.Unlock()
	}()
	size := func(sz runner.WindowSize) {
		select {
		case h.resize <- sz:
		default:
		}
	}
	size(runner.WindowSize{Width: req.Width, Height: req.Height})
	go func() { _, _ = io.Copy(h.in, stream) }()
	for {
		select {
		case <-ctx.Done():
			return -1, nil
		case sz := <-req.Resize:
			size(sz)
		case p, ok := <-ch:
			if !ok {
				return -1, nil
			}
			if _, err := stream.Write(p); err != nil {
				return -1, nil
			}
		case <-h.done:
			for len(ch) > 0 {
				_, _ = stream.Write(<-ch)
			}
			return h.code, h.err
		}
	}
}

// openShell returns the session's running shell or starts one.
func (s *Service) openShell(sessionID, ref string, req runner.AttachReq) *shell {
	l := s.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if h := l.shells[sessionID]; h != nil {
		return h
	}
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	h := &shell{in: pw, resize: make(chan runner.WindowSize, 8), cancel: cancel, done: make(chan struct{}), viewers: map[chan []byte]struct{}{}}
	req.Resize = h.resize
	l.shells[sessionID] = h
	go func() {
		h.code, h.err = s.Runner.Attach(ctx, ref, req, &rw{pr, h})
		cancel()
		pr.Close()
		l.mu.Lock()
		if l.shells[sessionID] == h {
			delete(l.shells, sessionID)
		}
		l.mu.Unlock()
		close(h.done)
	}()
	return h
}

// closeShells hangs up the terminals of the sessions with these ids.
func (s *Service) closeShells(ids ...string) {
	l := s.state()
	var hs []*shell
	l.mu.Lock()
	for _, id := range ids {
		if h := l.shells[id]; h != nil {
			hs = append(hs, h)
			h.cancel()
		}
	}
	l.mu.Unlock()
	for _, h := range hs {
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
		}
	}
}

type rw struct {
	io.Reader
	io.Writer
}

// SessionShell opens the terminal of a session, resuming its sandbox first.
// Everyone who opens it sees the same shell.
func (s *Service) SessionShell(ctx context.Context, actor *store.User, id string, req ShellReq) (AttachFunc, error) {
	e, err := s.ResumeSession(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if req.Root || len(req.Command) > 0 {
		return s.SandboxShell(ctx, actor, e.Sandbox, req)
	}
	x, err := s.runningSandbox(ctx, actor, e.Sandbox)
	if err != nil {
		return nil, err
	}
	env := s.sandboxEnv(ctx, actor, x)
	// The prompt would show the sandbox's name. Runs once, after .bashrc.
	env["PROMPT_COMMAND"] = `PS1=${PS1//\\h/cot}; unset PROMPT_COMMAND`
	ar := attachReq(req, env)
	ar.Command = []string{"sh", "-c", `cd "$1" 2>/dev/null; ` + loginShell, "sh", e.Cwd}
	return func(ctx context.Context, stream io.ReadWriter) (int, error) {
		defer func() {
			// The idle time counts from when the terminal was last open.
			_ = s.Store.UpdateSession(context.WithoutCancel(ctx), id, store.SessionUpdate{})
		}()
		defer s.trackAttach(x.ID)()
		return s.openShell(id, x.DriverRef, ar).view(ctx, stream, req)
	}, nil
}

// AttachFunc runs a prepared interactive session on stream and returns the
// exit code. Preparing first lets the API report authorization errors as
// normal HTTP responses before it takes over the connection.
type AttachFunc func(ctx context.Context, stream io.ReadWriter) (int, error)
