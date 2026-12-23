package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

func (s *Server) sessionRoutes(m *http.ServeMux, v string) {
	svc := s.Svc
	m.HandleFunc("GET "+v+"/sandboxes/{name}/sessions", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListSessions(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("POST "+v+"/sandboxes/{name}/sessions", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.CreateSessionReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.CreateSession(r.Context(), u, r.PathValue("name"), req)
	}))
	// Sessions, each in its own sandbox.
	m.HandleFunc("GET "+v+"/sessions", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListMySessions(r.Context(), u)
	}))
	m.HandleFunc("POST "+v+"/sessions", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.StartSessionReq
		if err := decodeMax(r, &req, maxMessage); err != nil {
			return nil, err
		}
		// Finish (or clean up) even if the browser goes away.
		return svc.StartSession(context.WithoutCancel(r.Context()), u, req)
	}))
	m.HandleFunc("GET "+v+"/harness-options", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.HarnessOptions(r.Context(), u)
	}))
	m.HandleFunc("GET "+v+"/github/repos", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GitHubRepos(r.Context(), u)
	}))
	m.HandleFunc("GET "+v+"/github/branches", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GitHubBranches(r.Context(), u, r.URL.Query().Get("repo"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/changes", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SessionChanges(r.Context(), u, r.PathValue("id"), r.URL.Query().Get("scope"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/files", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SessionFiles(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/file", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ReadFile(r.Context(), u, r.PathValue("id"), r.URL.Query().Get("path"))
	}))
	m.HandleFunc("PUT "+v+"/sessions/{id}/file", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.File
		// In JSON one byte takes up to six.
		if err := decodeMax(r, &req, 8*service.MaxFile); err != nil {
			return nil, err
		}
		// Do not stop halfway if the browser goes away.
		return svc.WriteFile(context.WithoutCancel(r.Context()), u, r.PathValue("id"), req)
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/ports", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SessionPorts(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/work", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SessionWork(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetSession(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("DELETE "+v+"/sessions/{id}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.DeleteSession(context.WithoutCancel(r.Context()), u, r.PathValue("id"), r.URL.Query().Get("force") == "true")
	}))
	m.HandleFunc("POST "+v+"/sessions/{id}/{action}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		ctx, id := r.Context(), r.PathValue("id")
		switch r.PathValue("action") {
		case "prompt":
			var req proto.PromptReq
			if err := decodeMax(r, &req, maxMessage); err != nil {
				return nil, err
			}
			return nil, svc.Prompt(context.WithoutCancel(ctx), u, id, req.Text, req.Images...)
		case "title":
			var req struct {
				Title string `json:"title"`
			}
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return nil, svc.RenameSession(ctx, u, id, req.Title)
		case "seen":
			return nil, svc.SeeSession(ctx, u, id)
		case "cancel":
			return nil, svc.CancelTurn(ctx, u, id)
		case "permission":
			var req proto.PermissionReq
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return nil, svc.ResolvePermission(ctx, u, id, req)
		case "mode":
			var req proto.ModeReq
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return nil, svc.SetMode(ctx, u, id, req.ModeID)
		case "config":
			var req proto.ConfigReq
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return nil, svc.SetConfig(ctx, u, id, req)
		case "agent":
			var req struct {
				Harness string `json:"harness"`
			}
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return svc.SwitchAgent(context.WithoutCancel(ctx), u, id, req.Harness)
		case "stop":
			return nil, svc.StopSession(context.WithoutCancel(ctx), u, id)
		case "preview":
			var req struct {
				Port int `json:"port"`
			}
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			// Behind the public proxy there are no ports to show it on.
			if auth.SignedIn(ctx) {
				return nil, fmt.Errorf("%w: previews work at Cot's address in your tailnet or on the machine that runs it, not at this public address", service.ErrInvalid)
			}
			return svc.OpenPreview(context.WithoutCancel(ctx), u, id, req.Port)
		case "resume":
			return svc.ResumeSession(context.WithoutCancel(ctx), u, id)
		}
		return nil, store.ErrNotFound
	}))
	m.HandleFunc("POST "+v+"/sessions/{id}/queue/{message}/send", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.SendQueued(context.WithoutCancel(r.Context()), u, r.PathValue("id"), r.PathValue("message"))
	}))
	m.HandleFunc("DELETE "+v+"/sessions/{id}/queue/{message}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.RemoveQueued(r.Context(), u, r.PathValue("id"), r.PathValue("message"))
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/images/{image}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		i, err := svc.SessionImage(r.Context(), u, r.PathValue("id"), r.PathValue("image"))
		if err != nil {
			return nil, err
		}
		return writeImage(w, i, "private, max-age=86400, immutable")
	}))
	// An image file in the sandbox, which the agent may change at any time.
	m.HandleFunc("GET "+v+"/sessions/{id}/image", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		i, err := svc.ReadImage(r.Context(), u, r.PathValue("id"), r.URL.Query().Get("path"))
		if err != nil {
			return nil, err
		}
		return writeImage(w, i, "private, no-cache")
	}))
	m.HandleFunc("GET "+v+"/sessions/{id}/events", s.wrap(s.sessionEvents))
}

// sessionEvents streams a session as Server-Sent Events: stored events after
// ?after=N (or Last-Event-ID) with their id, then live ones. Ephemeral events
// (deltas, status changes) carry no id.
func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		after, _ = strconv.ParseInt(id, 10, 64)
	}
	backlog, ch, cancel, err := s.Svc.SessionStream(r.Context(), u, r.PathValue("id"), after)
	if err != nil {
		return nil, err
	}
	defer cancel()
	fl, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("streaming unsupported")
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Add("Vary", "Accept-Encoding")
	// A long session replays megabytes of JSON, often over the tailnet.
	var out io.Writer = w
	flush := fl.Flush
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		defer z.Close()
		out = z
		flush = func() { _ = z.Flush(); fl.Flush() }
	}
	w.WriteHeader(http.StatusOK)
	last := after
	send := func(ev *store.SessionEvent) error {
		b, _ := json.Marshal(ev)
		var err error
		if ev.ID != 0 {
			_, err = fmt.Fprintf(out, "id: %d\ndata: %s\n\n", ev.ID, b)
		} else {
			_, err = fmt.Fprintf(out, "data: %s\n\n", b)
		}
		return err
	}
	for _, ev := range backlog {
		if send(ev) != nil {
			return hijacked, nil
		}
		last = ev.ID
	}
	// Tell the client the backlog is complete.
	_, _ = fmt.Fprint(out, "event: ready\ndata: {}\n\n")
	flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return hijacked, nil
		case <-tick.C:
			if _, err := fmt.Fprint(out, ": keep-alive\n\n"); err != nil {
				return hijacked, nil
			}
		case ev, ok := <-ch:
			if !ok {
				return hijacked, nil // dropped as slow: the client reconnects
			}
			if ev.ID != 0 {
				if ev.ID <= last {
					continue
				}
				last = ev.ID
			}
			if send(ev) != nil {
				return hijacked, nil
			}
		}
		flush()
	}
}

// writeImage sends an image that no page may treat as a document.
func writeImage(w http.ResponseWriter, i store.Image, cache string) (any, error) {
	h := w.Header()
	h.Set("Content-Type", i.MimeType)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", cache)
	_, _ = w.Write(i.Data)
	return hijacked, nil
}
