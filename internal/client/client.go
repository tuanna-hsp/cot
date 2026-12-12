// Package client talks to twinboxd over its Unix socket.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/sugetek/twinbox/internal/api"
)

// DefaultSocket is twinboxd's default socket path.
const DefaultSocket = "/run/twinbox/twinboxd.sock"

// Client is an API client.
type Client struct {
	Socket  string
	DevUser string // honored only by dev builds of twinboxd
	http    *http.Client
}

// New returns a client for socket.
func New(socket string) *Client {
	c := &Client{Socket: socket}
	c.http = &http.Client{Transport: &http.Transport{DialContext: c.dial}}
	return c
}

func (c *Client) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", c.Socket)
}

// Error is an API error.
type Error struct {
	Status int
	Body   api.ErrorBody
}

func (e *Error) Error() string { return e.Body.Error }

// Do sends a JSON request and decodes a JSON response into out (if non-nil).
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://twinboxd"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.DevUser != "" {
		req.Header.Set(api.DevHeader, c.DevUser)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach twinboxd at %s: %w", c.Socket, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode}
		if err := json.NewDecoder(resp.Body).Decode(&e.Body); err != nil {
			e.Body.Error = resp.Status
		}
		return e
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Attach opens a raw PTY stream at path (a .../shell endpoint).
func (c *Client) Attach(ctx context.Context, path string, q url.Values) (net.Conn, *bufio.Reader, error) {
	conn, err := c.dial(ctx, "", "")
	if err != nil {
		return nil, nil, fmt.Errorf("cannot reach twinboxd at %s: %w", c.Socket, err)
	}
	u := path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://twinboxd"+u, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", api.UpgradeProto)
	if c.DevUser != "" {
		req.Header.Set(api.DevHeader, c.DevUser)
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		e := &Error{Status: resp.StatusCode}
		if err := json.NewDecoder(resp.Body).Decode(&e.Body); err != nil {
			e.Body.Error = resp.Status
		}
		return nil, nil, e
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), api.UpgradeProto) {
		conn.Close()
		return nil, nil, fmt.Errorf("unexpected upgrade %q", resp.Header.Get("Upgrade"))
	}
	return conn, br, nil
}
