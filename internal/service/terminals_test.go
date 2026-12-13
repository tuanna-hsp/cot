package service

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

func connection(as []AuthStatus, id string) *store.AuthConnection {
	for _, a := range as {
		if a.ID == id {
			return a.Connection
		}
	}
	return nil
}

// viewer is a browser tab with a terminal.
type viewer struct {
	in     *io.PipeWriter
	close  context.CancelFunc
	closed chan int
	mu     sync.Mutex
	out    bytes.Buffer
}

func (v *viewer) Write(p []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.out.Write(p)
}

func (v *viewer) wait(t *testing.T, want string) {
	t.Helper()
	var got string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		v.mu.Lock()
		got = v.out.String()
		v.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
	}
	t.Fatalf("no %q in %q", want, got)
}

func openTerminal(t *testing.T, e *env, id string) *viewer {
	t.Helper()
	f, err := e.svc.SessionShell(context.Background(), e.alice, id, ShellReq{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	v := &viewer{in: pw, close: cancel, closed: make(chan int, 1)}
	go func() {
		code, _ := f(ctx, &rw{pr, v})
		pr.Close()
		v.closed <- code
	}()
	return v
}

func TestTerminalOutlivesItsViewers(t *testing.T) {
	e, _ := workEnv(t)
	starts := make(chan runner.AttachReq, 8)
	e.fr.AttachHook = func(ctx context.Context, req runner.AttachReq, stream io.ReadWriter) (int, error) {
		starts <- req
		lines := make(chan string)
		go func() {
			b := make([]byte, 100)
			for {
				n, err := stream.Read(b)
				if err != nil {
					return
				}
				lines <- string(b[:n])
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return -1, ctx.Err()
			case l := <-lines:
				if l == "exit" {
					return 3, nil
				}
				_, _ = io.WriteString(stream, "ran "+l+"\n")
			}
		}
	}
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)

	a := openTerminal(t, e, s.ID)
	_, _ = io.WriteString(a.in, "server")
	a.wait(t, "ran server")
	req := <-starts
	if req.Command[len(req.Command)-1] != waitStatus(t, e, s.ID, store.SessionIdle).Cwd {
		t.Fatalf("not in the session's directory: %q", req.Command)
	}
	a.close()
	<-a.closed

	// The next viewer finds the same shell with its output; two can watch.
	b, c := openTerminal(t, e, s.ID), openTerminal(t, e, s.ID)
	b.wait(t, "ran server")
	c.wait(t, "ran server")
	_, _ = io.WriteString(b.in, "more")
	c.wait(t, "ran more")
	if len(starts) != 0 {
		t.Fatal("a second shell was started")
	}
	_, _ = io.WriteString(b.in, "exit")
	if x, y := <-b.closed, <-c.closed; x != 3 || y != 3 {
		t.Fatalf("exit codes %d, %d", x, y)
	}

	// A pause ends it, also when nobody watches.
	d := openTerminal(t, e, s.ID)
	_, _ = io.WriteString(d.in, "again")
	d.wait(t, "ran again")
	d.close()
	<-d.closed
	e.svc.Defaults.IdleTimeout = time.Nanosecond
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		e.svc.PauseIdle(context.Background())
		if s, _ := e.svc.Store.GetSession(context.Background(), s.ID); s.Status == store.SessionEnded {
			break
		}
	}
	waitStatus(t, e, s.ID, store.SessionEnded)
	l := e.svc.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.shells) != 0 {
		t.Fatal("the shell survived the pause")
	}
}

func TestScrollbackIsBounded(t *testing.T) {
	h := &shell{viewers: map[chan []byte]struct{}{}}
	line := strings.Repeat("x", 99) + "\n"
	for range scrollback / 50 {
		_, _ = h.Write([]byte(line))
	}
	if len(h.out) > scrollback || len(h.out) < scrollback/2 || len(h.out)%100 != 0 {
		t.Fatalf("kept %d bytes", len(h.out))
	}
}

func TestListShowsWhatHappens(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	old := startEcho(t, e, e.alice, "")
	waitStatus(t, e, old.ID, store.SessionIdle)
	s := startEcho(t, e, e.alice, "please do it")
	if got := waitStatus(t, e, s.ID, store.SessionWaiting); !strings.HasPrefix(got.Step, "Write ") {
		t.Fatalf("step %q", got.Step)
	}
	// Opening a terminal is not news.
	if _, err := e.svc.ResumeSession(ctx, e.alice, old.ID); err != nil {
		t.Fatal(err)
	}
	ls, err := e.svc.Store.ListSessionsOfOwner(ctx, "alice")
	if err != nil || len(ls) != 2 || ls[0].ID != s.ID {
		t.Fatalf("looking at a session moved it up: %v", err)
	}
}

func TestCredentialStatusFollowsTurns(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	h := e.svc.Harnesses["echo"]
	h.Strategy, h.TokenEnv = "env_token", "ECHO_TOKEN"
	e.svc.Harnesses["echo"] = h
	if _, err := e.svc.SetToken(ctx, e.alice, "echo", "secret", ""); err != nil {
		t.Fatal(err)
	}
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)
	for _, c := range []struct {
		kind, msg, want string
	}{
		{proto.KindTurnFailed, "the network is down", "unverified"},
		{proto.KindTurnCompleted, "", "ok"},
		{proto.KindTurnFailed, "Authentication required", "error"},
	} {
		e.svc.credentialUsed(ctx, s.ID, c.kind == proto.KindTurnFailed, c.msg)
		as, err := e.svc.ListAuth(ctx, e.alice)
		if err != nil {
			t.Fatal(err)
		}
		if got := connection(as, "echo"); got == nil || got.Status != c.want {
			t.Fatalf("after %s %q: %+v, want %s", c.kind, c.msg, got, c.want)
		}
	}
	// Codex writes its login itself.
	if as, _ := e.svc.ListAuth(ctx, e.alice); connection(as, "codex") != nil {
		t.Fatal("codex is connected without a login")
	}
	_ = e.fr.WriteVaultFile(ctx, "alice", "codex", "auth.json", []byte("{}"))
	if as, _ := e.svc.ListAuth(ctx, e.alice); connection(as, "codex") == nil {
		t.Fatal("the codex login is not shown")
	}
}
