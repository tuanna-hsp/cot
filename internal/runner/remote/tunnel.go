package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

// A runner that cotd cannot reach, such as one behind NAT while cotd runs in
// a cloud, connects out to cotd instead and keeps one connection open: a
// WebSocket, which proxies pass, carrying yamux. cotd opens a stream in it
// for each connection that it would otherwise dial, and the runner serves
// its usual API on them. The runner opens no streams of its own: it cannot
// call cotd through the tunnel.

// TunnelPath is where a runner connects to cotd.
const TunnelPath = "/api/v1/runners/connect"

// tunnelLimit is the largest WebSocket message; yamux frames are smaller.
const tunnelLimit = 16 << 20

func yamuxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.LogOutput = io.Discard
	// Below the idle timeouts of common proxies (60 s for AWS ALB).
	c.KeepAliveInterval = 20 * time.Second
	return c
}

// TunnelAuth is the Authorization value a runner connects with.
func TunnelAuth(id, secret string) string { return "Bearer " + id + "." + secret }

// ParseTunnelAuth splits an Authorization value into runner ID and secret.
func ParseTunnelAuth(h string) (id, secret string, ok bool) {
	v, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		return "", "", false
	}
	return strings.Cut(v, ".")
}

// AcceptTunnel takes a runner's connection, once cotd has checked who it is,
// and returns the session through which cotd reaches it.
func AcceptTunnel(w http.ResponseWriter, r *http.Request) (*yamux.Session, error) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(tunnelLimit)
	// The connection outlives the request's context.
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	sess, err := yamux.Client(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return sess, nil
}

// TunnelURL turns cotd's address into the WebSocket URL of its tunnel.
func TunnelURL(server string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(server, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not cotd's address, such as https://cot.example.com", server)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("cotd's address %q starts with neither https:// nor http://", server)
	}
	u.Path += TunnelPath
	return u.String(), nil
}

// ServeTunnel connects to cotd and serves h through the tunnel until ctx
// ends, connecting again whenever the connection drops.
func ServeTunnel(ctx context.Context, server, id, secret string, h http.Handler, log *slog.Logger) error {
	target, err := TunnelURL(server)
	if err != nil {
		return err
	}
	wait := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := serveOnce(ctx, target, id, secret, h)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(start) > time.Minute {
			wait = time.Second
		}
		log.Warn("connection to cotd lost; connecting again", "server", server, "in", wait, "err", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
	return nil
}

// ErrTunnelRefused is returned when cotd does not take the runner.
var ErrTunnelRefused = errors.New("cotd refused this runner")

func serveOnce(ctx context.Context, target, id, secret string, h http.Handler) error {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ws, resp, err := websocket.Dial(dctx, target, &websocket.DialOptions{
		HTTPHeader:      http.Header{"Authorization": {TunnelAuth(id, secret)}},
		CompressionMode: websocket.CompressionDisabled,
	})
	cancel()
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound) {
			return fmt.Errorf("%w (%s): it was removed, or joined again elsewhere; join it again", ErrTunnelRefused, resp.Status)
		}
		return err
	}
	ws.SetReadLimit(tunnelLimit)
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	sess, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer sess.Close()
	hs := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		select {
		case <-ctx.Done():
		case <-sess.CloseChan():
		}
		_ = hs.Close()
	}()
	err = hs.Serve(sess)
	if errors.Is(err, http.ErrServerClosed) {
		err = errors.New("the connection closed")
	}
	return err
}
