package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// PreviewPorts lends out the ports that previews are served on (package
// preview). Lease returns the port that shows target of the session.
type PreviewPorts interface {
	Lease(owner, session string, target int) (int, error)
}

// Preview is where a web app of a session is shown.
type Preview struct {
	// Port of cotd, on the same host name as the web UI.
	Port int `json:"port"`
}

var (
	// ErrPaused is returned for a session whose sandbox does not run.
	ErrPaused = errors.New("the session is paused")
	// ErrNoAnswer is returned for a port that nothing listens on.
	ErrNoAnswer = errors.New("nothing answers on this port")
)

// OpenPreview resumes the session and makes the web app on a port of its
// sandbox available to its owner.
func (s *Service) OpenPreview(ctx context.Context, actor *store.User, id string, target int) (*Preview, error) {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return nil, err
	}
	if s.Previews == nil {
		return nil, invalid("previews are turned off; start cotd with --preview-ports to use them")
	}
	if target < 1 || target > 65535 {
		return nil, invalid("a port is a number from 1 to 65535")
	}
	if _, _, err := s.resumed(ctx, actor, id); err != nil {
		return nil, err
	}
	p, err := s.Previews.Lease(actor.ID, id, target)
	if err != nil {
		return nil, invalid("%v", err)
	}
	return &Preview{Port: p}, nil
}

// SessionPorts lists the ports that programs in the session listen on. It
// does not resume a paused session: the UI asks again and again.
func (s *Service) SessionPorts(ctx context.Context, actor *store.User, id string) ([]int, error) {
	x, err := s.previewSandbox(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	var out proto.PortsInfo
	err = s.agentDo(ctx, x, "GET", "/v1/ports", nil, &out)
	var ae *agentError
	if errors.As(err, &ae) && ae.Code == http.StatusNotFound {
		return nil, errOldAgent
	}
	return out.Ports, err
}

var errOldAgent = invalid("this session still runs an older version of Cot, without previews; it updates when it is next paused and resumed")

func (s *Service) previewSandbox(ctx context.Context, actor *store.User, id string) (*store.Sandbox, error) {
	_, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if x.Status != store.SandboxRunning {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, ErrPaused)
	}
	return x, nil
}

// UsePreview checks that actor may see the session's apps now, and keeps the
// session from being paused until done is called.
func (s *Service) UsePreview(ctx context.Context, actor *store.User, id string) (done func(), err error) {
	x, err := s.previewSandbox(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	untrack := s.trackAttach(x.ID)
	return func() {
		s.previewUsed(context.WithoutCancel(ctx), id)
		untrack()
	}, nil
}

// previewUsed counts a request as activity, at most once a minute: a page
// can make hundreds.
func (s *Service) previewUsed(ctx context.Context, id string) {
	l := s.state()
	l.mu.Lock()
	recent := time.Since(l.previewed[id]) < time.Minute
	if !recent {
		l.previewed[id] = time.Now()
		for k, t := range l.previewed {
			if time.Since(t) > time.Hour {
				delete(l.previewed, k)
			}
		}
	}
	l.mu.Unlock()
	if !recent {
		_ = s.Store.UpdateSession(ctx, id, store.SessionUpdate{})
	}
}

// DialSession connects to a port of the session's sandbox, on its loopback.
func (s *Service) DialSession(ctx context.Context, actor *store.User, id string, port int) (net.Conn, error) {
	x, err := s.previewSandbox(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	token, err := s.Store.SandboxAgentToken(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	conn, err := s.Runner.DialAgent(ctx, x.DriverRef)
	if err != nil {
		return nil, fmt.Errorf("sandbox agent unreachable: %w", err)
	}
	// A context that ends must not leave the handshake hanging.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(conn)
	res, err := dialHandshake(conn, br, token, port)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&e)
		switch res.StatusCode {
		case http.StatusBadGateway:
			return nil, ErrNoAnswer
		case http.StatusNotFound:
			return nil, errOldAgent
		}
		return nil, &agentError{Code: res.StatusCode, Msg: e.Error}
	}
	_ = conn.SetDeadline(time.Time{})
	return &dialedConn{Conn: conn, r: br}, nil
}

func dialHandshake(conn net.Conn, br *bufio.Reader, token string, port int) (*http.Response, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("http://agent/v1/dial?port=%d", port), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", proto.DialUpgrade)
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	return http.ReadResponse(br, req)
}

// dialedConn reads what arrived with the answer first.
type dialedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *dialedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
