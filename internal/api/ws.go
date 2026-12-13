package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Browser terminals use WebSocket: binary frames carry PTY bytes both ways,
// text frames from the client carry JSON control messages
// ({"type":"resize","cols":N,"rows":N}). Origin is enforced by the web
// listener's guard before the request gets here.
var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  32 << 10,
	WriteBufferSize: 32 << 10,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func (s *Server) terminalRoutes(m *http.ServeMux, v string) {
	svc := s.Svc
	m.HandleFunc("GET "+v+"/sandboxes/{name}/terminal", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		req, resize := wsShellReq(r)
		f, err := svc.SandboxShell(r.Context(), u, r.PathValue("name"), req)
		if err != nil {
			return nil, err
		}
		return s.serveWS(w, r, f, resize)
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/terminal", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		req, resize := wsShellReq(r)
		f, err := svc.SessionShell(r.Context(), u, r.PathValue("id"), req)
		if err != nil {
			return nil, err
		}
		return s.serveWS(w, r, f, resize)
	}))
	m.HandleFunc("GET "+v+"/auth/{harness}/login", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		req, resize := wsShellReq(r)
		f, err := svc.Login(r.Context(), u, r.PathValue("harness"), service.LoginReq{Width: req.Width, Height: req.Height, Resize: resize})
		if errors.Is(err, service.ErrInvalid) {
			// A browser cannot read why a WebSocket was refused: say it there.
			msg := strings.TrimPrefix(err.Error(), service.ErrInvalid.Error()+": ")
			f = func(_ context.Context, w io.ReadWriter) (int, error) {
				_, _ = io.WriteString(w, strings.ToUpper(msg[:1])+msg[1:]+".\r\n")
				return 1, nil
			}
		} else if err != nil {
			return nil, err
		}
		return s.serveWS(w, r, f, resize)
	}))
	m.HandleFunc("GET "+v+"/environments/{name}/terminal", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		req, resize := wsShellReq(r)
		f, err := svc.EnvironmentShell(r.Context(), u, r.PathValue("name"), req)
		if err != nil {
			return nil, err
		}
		return s.serveWS(w, r, f, resize)
	}))
}

func wsShellReq(r *http.Request) (service.ShellReq, chan runner.WindowSize) {
	req := shellReq(r)
	req.Command = nil // browsers get a login shell only
	if req.Width <= 0 || req.Height <= 0 {
		req.Width, req.Height = 120, 32
	}
	resize := make(chan runner.WindowSize, 8)
	req.Resize = resize
	return req, resize
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request, run service.AttachFunc, resize chan runner.WindowSize) (any, error) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return hijacked, nil // Upgrade already wrote the error
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		defer cancel()
		for {
			typ, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if typ == websocket.BinaryMessage {
				if _, err := pw.Write(data); err != nil {
					return
				}
				continue
			}
			var c struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &c) == nil && c.Type == "resize" && c.Cols > 0 && c.Rows > 0 && c.Cols < 1000 && c.Rows < 1000 {
				select {
				case resize <- runner.WindowSize{Width: c.Cols, Height: c.Rows}:
				default:
				}
			}
		}
	}()
	out := &wsWriter{c: conn}
	code, err := run(ctx, &rwPair{r: pr, w: out})
	if err != nil {
		s.Log.Warn("terminal ended with error", "err", err)
	}
	msg := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "exit "+itoa(code))
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	return hijacked, nil
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

type wsWriter struct {
	mu sync.Mutex
	c  *websocket.Conn
}

func (w *wsWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.c.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

type rwPair struct {
	r io.Reader
	w io.Writer
}

func (p *rwPair) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *rwPair) Write(b []byte) (int, error) { return p.w.Write(b) }
