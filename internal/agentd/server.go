package agentd

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
)

// Server is the agent's HTTP API (see package proto).
type Server struct {
	Manager *Manager
	Token   string // required bearer token; "" refuses every session call
	Version string
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) == 1
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "version": s.Version})
	})
	auth := func(h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.authorized(r) {
				writeErr(w, http.StatusUnauthorized, errors.New("missing or wrong agent token"))
				return
			}
			h(w, r)
		}
	}
	withSession := func(h func(http.ResponseWriter, *http.Request, *Session)) http.HandlerFunc {
		return auth(func(w http.ResponseWriter, r *http.Request) {
			sess, err := s.Manager.Get(r.PathValue("id"))
			if err != nil {
				writeErr(w, http.StatusNotFound, err)
				return
			}
			h(w, r, sess)
		})
	}
	decode := func(w http.ResponseWriter, r *http.Request, v any) bool {
		// Prompts may carry 20 MB of images, in base64.
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(v); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return false
		}
		return true
	}
	opErr := func(w http.ResponseWriter, err error) {
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, ErrBusy), errors.Is(err, ErrEnded):
			writeErr(w, http.StatusConflict, err)
		default:
			writeErr(w, http.StatusBadRequest, err)
		}
	}

	mux.HandleFunc("GET /v1/sessions", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.Manager.List())
	}))
	mux.HandleFunc("POST /v1/sessions", auth(func(w http.ResponseWriter, r *http.Request) {
		var req proto.StartSessionReq
		if !decode(w, r, &req) {
			return
		}
		sess, err := s.Manager.Start(req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, sess.Info())
	}))
	mux.HandleFunc("GET /v1/sessions/{id}", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		writeJSON(w, 200, sess.Info())
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/prompt", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		var req proto.PromptReq
		if !decode(w, r, &req) {
			return
		}
		opErr(w, sess.Prompt(req))
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/cancel", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		opErr(w, sess.Cancel())
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/permission", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		var req proto.PermissionReq
		if !decode(w, r, &req) {
			return
		}
		opErr(w, sess.ResolvePermission(req))
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/mode", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		var req proto.ModeReq
		if !decode(w, r, &req) {
			return
		}
		opErr(w, sess.SetMode(req.ModeID))
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/config", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		var req proto.ConfigReq
		if !decode(w, r, &req) {
			return
		}
		opErr(w, sess.SetConfig(req.ID, req.Value))
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/stop", withSession(func(w http.ResponseWriter, r *http.Request, sess *Session) {
		sess.Stop()
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /v1/sessions/{id}/ack", auth(func(w http.ResponseWriter, r *http.Request) {
		var req proto.AckReq
		if !decode(w, r, &req) {
			return
		}
		err := s.Manager.Ack(r.PathValue("id"), req.Seq)
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		opErr(w, err)
	}))
	mux.HandleFunc("GET /v1/sessions/{id}/events", withSession(s.events))
	s.toolRoutes(mux)
	s.portRoutes(mux, auth)
	return mux
}

// events streams NDJSON: the durable backlog after ?after=N, then live events
// (durable and ephemeral). Blank lines are keep-alives.
func (s *Server) events(w http.ResponseWriter, r *http.Request, sess *Session) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	backlog, ch, cancel := sess.Subscribe(after)
	defer cancel()
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	last := after
	for _, ev := range backlog {
		if enc.Encode(ev) != nil {
			return
		}
		last = ev.Seq
	}
	if fl != nil {
		fl.Flush()
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if _, err := w.Write([]byte("\n")); err != nil {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return // dropped as slow, or session forgotten: client reconnects
			}
			if ev.Seq != 0 {
				if ev.Seq <= last {
					continue // already sent in the backlog
				}
				last = ev.Seq
			}
			if enc.Encode(ev) != nil {
				return
			}
		}
		if fl != nil {
			fl.Flush()
		}
	}
}
