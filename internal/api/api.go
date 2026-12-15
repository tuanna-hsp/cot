// Package api is cotd's HTTP/JSON transport. Handlers resolve the caller,
// decode input and call the service, which performs every authorization check.
package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

// UpgradeProto is the Upgrade token for raw PTY streams.
const UpgradeProto = "cot-pty"

// DevHeader selects a user in dev builds of cotd only.
const DevHeader = auth.DevUserHeader

// ErrorBody is the JSON error shape.
type ErrorBody struct {
	Error    string `json:"error"`
	Code     string `json:"code"`
	Findings any    `json:"findings,omitempty"`
}

// Server serves the API.
type Server struct {
	Svc *service.Service
	Log *slog.Logger
}

type handler func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error)

func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		u, err := auth.Resolve(r, s.Svc.Store)
		var out any
		if err == nil {
			out, err = h(w, r, u)
		}
		who := ""
		if u != nil {
			who = u.ID
		}
		if err != nil {
			status, body := toError(err)
			s.Log.Info("request", "method", r.Method, "path", r.URL.Path, "user", who, "status", status, "err", err, "ms", time.Since(start).Milliseconds())
			writeJSON(w, status, body)
			return
		}
		s.Log.Info("request", "method", r.Method, "path", r.URL.Path, "user", who, "status", 200, "ms", time.Since(start).Milliseconds())
		if out == hijacked {
			return
		}
		if out == nil {
			out = map[string]bool{"ok": true}
		}
		// An empty list is [], not null: clients tell it apart from "no answer".
		if v := reflect.ValueOf(out); v.Kind() == reflect.Slice && v.IsNil() {
			out = []any{}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

var hijacked = new(struct{})

func toError(err error) (int, ErrorBody) {
	var sf service.ScanFailed
	var uw service.UnsavedWork
	switch {
	case errors.As(err, &uw):
		return http.StatusConflict, ErrorBody{Error: err.Error(), Code: "unsaved_work"}
	case errors.As(err, &sf):
		return http.StatusUnprocessableEntity, ErrorBody{Error: err.Error(), Code: "scan_failed", Findings: sf.Findings}
	case errors.Is(err, auth.ErrSignIn):
		return http.StatusUnauthorized, ErrorBody{Error: err.Error(), Code: "signin"}
	case errors.Is(err, auth.ErrUnauthenticated):
		return http.StatusUnauthorized, ErrorBody{Error: err.Error(), Code: "unauthenticated"}
	case errors.Is(err, authz.ErrDenied):
		return http.StatusForbidden, ErrorBody{Error: err.Error(), Code: "denied"}
	case errors.Is(err, store.ErrNotFound), errors.Is(err, runner.ErrNotFound):
		return http.StatusNotFound, ErrorBody{Error: err.Error(), Code: "not_found"}
	case errors.Is(err, store.ErrLocked):
		return http.StatusConflict, ErrorBody{Error: err.Error(), Code: "locked"}
	case errors.Is(err, store.ErrConflict):
		return http.StatusConflict, ErrorBody{Error: err.Error(), Code: "conflict"}
	case errors.Is(err, store.ErrQuota):
		return http.StatusTooManyRequests, ErrorBody{Error: err.Error(), Code: "quota"}
	case errors.Is(err, service.ErrInvalid):
		return http.StatusBadRequest, ErrorBody{Error: err.Error(), Code: "invalid"}
	}
	return http.StatusInternalServerError, ErrorBody{Error: err.Error(), Code: "internal"}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func decode(r *http.Request, v any) error { return decodeMax(r, v, 1<<20) }

// maxMessage fits a message with 20 MB of images, in base64.
const maxMessage = 32 << 20

func decodeMax(r *http.Request, v any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: bad JSON body: %v", service.ErrInvalid, err)
	}
	return nil
}

// Handler returns the API routes.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	v := "/api/v1"
	svc := s.Svc

	m.HandleFunc("GET "+v+"/whoami", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return struct {
			*store.User
			SignedIn bool `json:"signed_in,omitempty"` // with a cookie, which Sign out ends
		}{u, auth.SignedIn(r.Context())}, nil
	}))
	m.HandleFunc("GET "+v+"/quota", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetQuota(r.Context(), u)
	}))
	m.HandleFunc("GET "+v+"/runners", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListRunners(r.Context(), u)
	}))
	m.HandleFunc("GET "+v+"/runner-invites", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListRunnerInvites(r.Context(), u)
	}))
	m.HandleFunc("DELETE "+v+"/runner-invites/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.CancelRunnerInvite(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("POST "+v+"/runners", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.AddRunnerReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.AddRunner(r.Context(), u, req)
	}))
	m.HandleFunc("PUT "+v+"/runners/{name}/users", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Users []string `json:"users"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetRunnerUsers(r.Context(), u, r.PathValue("name"), req.Users)
	}))
	m.HandleFunc("DELETE "+v+"/runners/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.RemoveRunner(r.Context(), u, r.PathValue("name"))
	}))
	// A machine joining as a runner is no user: its one-time token is the
	// proof, so this route skips identity.
	m.HandleFunc("POST "+v+"/runners/join", func(w http.ResponseWriter, r *http.Request) {
		var req service.JoinReq
		err := decode(r, &req)
		var out *service.JoinResult
		if err == nil {
			out, err = svc.JoinRunner(r.Context(), req)
		}
		if err != nil {
			status, body := toError(err)
			s.Log.Info("request", "method", r.Method, "path", r.URL.Path, "status", status, "err", err)
			writeJSON(w, status, body)
			return
		}
		s.Log.Info("request", "method", r.Method, "path", r.URL.Path, "runner", out.Name, "status", 200)
		writeJSON(w, http.StatusOK, out)
	})
	// A runner that connects out to cotd. Like joining, it is no user: its
	// secret is the proof, checked before the connection is taken.
	m.HandleFunc("GET "+remote.TunnelPath, func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := remote.ParseTunnelAuth(r.Header.Get("Authorization"))
		rn, err := svc.TunnelRunner(r.Context(), id, secret)
		if err != nil {
			s.Log.Info("runner tunnel refused", "runner", id, "from", r.RemoteAddr)
			writeJSON(w, http.StatusUnauthorized, ErrorBody{Error: err.Error(), Code: "denied"})
			return
		}
		sess, err := remote.AcceptTunnel(w, r)
		if err != nil {
			s.Log.Warn("runner tunnel", "runner", rn.Name, "err", err)
			return
		}
		svc.UseTunnel(rn, sess)
	})
	m.HandleFunc("GET "+v+"/harnesses", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		if err := authz.Can(u, authz.ReadShared, authz.Resource{}); err != nil {
			return nil, err
		}
		return svc.Harnesses.List(), nil
	}))
	m.HandleFunc("GET "+v+"/audit", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		return svc.ListAudit(r.Context(), u, n)
	}))

	// Users
	m.HandleFunc("GET "+v+"/users", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListUsers(r.Context(), u)
	}))
	m.HandleFunc("POST "+v+"/users", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.AddUserReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.AddUser(r.Context(), u, req)
	}))
	m.HandleFunc("PUT "+v+"/users/{id}/role", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Role string `json:"role"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetRole(r.Context(), u, r.PathValue("id"), req.Role)
	}))
	m.HandleFunc("PUT "+v+"/users/{id}/max-running", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			MaxRunning int `json:"max_running_sandboxes"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetMaxRunning(r.Context(), u, r.PathValue("id"), req.MaxRunning)
	}))
	m.HandleFunc("PUT "+v+"/users/{id}/tailscale", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Login string `json:"login"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetTailscaleLogin(r.Context(), u, r.PathValue("id"), req.Login)
	}))
	m.HandleFunc("PUT "+v+"/users/{id}/signin-email", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Email string `json:"email"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetSignInEmail(r.Context(), u, r.PathValue("id"), req.Email)
	}))
	m.HandleFunc("DELETE "+v+"/users/{id}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.RemoveUser(r.Context(), u, r.PathValue("id"))
	}))

	// Environments
	m.HandleFunc("GET "+v+"/environments", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListEnvironments(r.Context(), u)
	}))
	m.HandleFunc("POST "+v+"/environments", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.CreateEnvironmentReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.CreateEnvironment(r.Context(), u, req)
	}))
	m.HandleFunc("GET "+v+"/environments/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetEnvironment(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("GET "+v+"/environments/{name}/agents", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.EnvironmentAgents(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("DELETE "+v+"/environments/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.DeleteEnvironment(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("POST "+v+"/environments/{name}/{action}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		ctx, name := r.Context(), r.PathValue("name")
		switch r.PathValue("action") {
		case "lock":
			return svc.LockEnvironment(ctx, u, name)
		case "unlock":
			return svc.UnlockEnvironment(ctx, u, name, r.URL.Query().Get("force") == "true")
		case "agents":
			var req service.InstallAgentsReq
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return svc.InstallAgents(ctx, u, name, req)
		case "shell":
			f, err := svc.EnvironmentShell(ctx, u, name, shellReq(r))
			if err != nil {
				return nil, err
			}
			return s.upgrade(w, r, f)
		}
		return nil, store.ErrNotFound
	}))
	m.HandleFunc("PUT "+v+"/environments/{name}/startup", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.StartupReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetStartup(r.Context(), u, r.PathValue("name"), req)
	}))
	m.HandleFunc("PUT "+v+"/environments/{name}/egress", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.EgressReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetEgress(r.Context(), u, r.PathValue("name"), req)
	}))
	m.HandleFunc("PUT "+v+"/environments/{name}/maintainers/{user}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SetMaintainer(r.Context(), u, r.PathValue("name"), r.PathValue("user"), true)
	}))
	m.HandleFunc("DELETE "+v+"/environments/{name}/maintainers/{user}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.SetMaintainer(r.Context(), u, r.PathValue("name"), r.PathValue("user"), false)
	}))

	// Snapshots
	m.HandleFunc("GET "+v+"/snapshots", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListSnapshots(r.Context(), u, r.URL.Query().Get("environment"))
	}))
	m.HandleFunc("POST "+v+"/snapshots", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.CreateSnapshotReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.CreateSnapshot(r.Context(), u, req)
	}))
	m.HandleFunc("DELETE "+v+"/snapshots/{environment}/{label}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.DeleteSnapshot(r.Context(), u, r.PathValue("environment"), r.PathValue("label"))
	}))

	// Sandboxes (always the caller's own)
	m.HandleFunc("GET "+v+"/sandboxes", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListSandboxes(r.Context(), u)
	}))
	m.HandleFunc("POST "+v+"/sandboxes", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.CloneReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.CreateSandbox(r.Context(), u, req)
	}))
	m.HandleFunc("GET "+v+"/sandboxes/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetSandbox(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("DELETE "+v+"/sandboxes/{name}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.DeleteSandbox(r.Context(), u, r.PathValue("name"))
	}))
	m.HandleFunc("POST "+v+"/sandboxes/{name}/{action}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		ctx, name := r.Context(), r.PathValue("name")
		switch r.PathValue("action") {
		case "start":
			return svc.SetSandboxRunning(ctx, u, name, true)
		case "stop":
			return svc.SetSandboxRunning(ctx, u, name, false)
		case "exec":
			var req service.ExecReq
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return svc.SandboxExec(ctx, u, name, req)
		case "shell":
			f, err := svc.SandboxShell(ctx, u, name, shellReq(r))
			if err != nil {
				return nil, err
			}
			return s.upgrade(w, r, f)
		}
		return nil, store.ErrNotFound
	}))

	// Credentials (always the caller's own)
	m.HandleFunc("GET "+v+"/secrets", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListSecrets(r.Context(), u)
	}))
	m.HandleFunc("PUT "+v+"/secrets", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.SecretReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetSecret(r.Context(), u, req)
	}))
	m.HandleFunc("DELETE "+v+"/secrets", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		q := r.URL.Query()
		return nil, svc.DeleteSecret(r.Context(), u, service.SecretReq{Scope: q.Get("scope"), Environment: q.Get("environment"), Name: q.Get("name")})
	}))
	m.HandleFunc("GET "+v+"/skills", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListSkills(r.Context(), u)
	}))
	m.HandleFunc("PUT "+v+"/skills", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.SkillReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetSkill(r.Context(), u, req)
	}))
	m.HandleFunc("PUT "+v+"/skills/archive", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.SkillUpload
		if err := decodeMax(r, &req, service.MaxSkillZip*4/3+4096); err != nil { // base64
			return nil, err
		}
		return svc.UploadSkill(r.Context(), u, req)
	}))
	m.HandleFunc("DELETE "+v+"/skills", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		q := r.URL.Query()
		return nil, svc.DeleteSkill(r.Context(), u, service.SkillReq{Scope: q.Get("scope"), Name: q.Get("name")})
	}))
	m.HandleFunc("GET "+v+"/mcp-servers", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListMCPServers(r.Context(), u)
	}))
	m.HandleFunc("PUT "+v+"/mcp-servers", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.MCPReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetMCPServer(r.Context(), u, req)
	}))
	m.HandleFunc("DELETE "+v+"/mcp-servers", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		q := r.URL.Query()
		return nil, svc.DeleteMCPServer(r.Context(), u, service.MCPReq{Scope: q.Get("scope"), Name: q.Get("name")})
	}))
	m.HandleFunc("GET "+v+"/automations", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListAutomations(r.Context(), u)
	}))
	m.HandleFunc("POST "+v+"/automations", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.AutomationReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.CreateAutomation(r.Context(), u, req)
	}))
	m.HandleFunc("PUT "+v+"/automations/{id}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req service.AutomationReq
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.UpdateAutomation(r.Context(), u, r.PathValue("id"), req)
	}))
	m.HandleFunc("DELETE "+v+"/automations/{id}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.DeleteAutomation(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("GET "+v+"/automations/{id}/hook-secret", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetHookSecret(r.Context(), u, r.PathValue("id"), false)
	}))
	m.HandleFunc("POST "+v+"/automations/{id}/hook-secret", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.GetHookSecret(r.Context(), u, r.PathValue("id"), true)
	}))
	m.HandleFunc("POST "+v+"/automations/{id}/run", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.RunAutomation(r.Context(), u, r.PathValue("id"))
	}))
	m.HandleFunc("POST "+v+"/schedule-preview", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Schedule string `json:"schedule"`
			Timezone string `json:"timezone"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.PreviewSchedule(r.Context(), u, req.Schedule, req.Timezone)
	}))
	m.HandleFunc("GET "+v+"/auth", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.ListAuth(r.Context(), u)
	}))
	m.HandleFunc("PUT "+v+"/auth/{harness}/token", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		var req struct {
			Token string `json:"token"`
			Label string `json:"label,omitempty"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return svc.SetToken(r.Context(), u, r.PathValue("harness"), req.Token, req.Label)
	}))
	m.HandleFunc("POST "+v+"/auth/{harness}/check", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return svc.CheckAuth(r.Context(), u, r.PathValue("harness"))
	}))
	m.HandleFunc("DELETE "+v+"/auth/{harness}", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		return nil, svc.RemoveAuth(r.Context(), u, r.PathValue("harness"))
	}))
	m.HandleFunc("POST "+v+"/auth/{harness}/login", s.wrap(func(w http.ResponseWriter, r *http.Request, u *store.User) (any, error) {
		sr := shellReq(r)
		f, err := svc.Login(r.Context(), u, r.PathValue("harness"), service.LoginReq{Width: sr.Width, Height: sr.Height})
		if err != nil {
			return nil, err
		}
		return s.upgrade(w, r, f)
	}))
	s.sessionRoutes(m, v)
	s.terminalRoutes(m, v)
	return m
}

func shellReq(r *http.Request) service.ShellReq {
	q := r.URL.Query()
	w, _ := strconv.Atoi(q.Get("w"))
	h, _ := strconv.Atoi(q.Get("h"))
	req := service.ShellReq{Root: q.Get("root") == "true", Width: w, Height: h}
	if c := q["cmd"]; len(c) > 0 {
		req.Command = c
	}
	return req
}

// upgrade switches the connection to a raw bidirectional PTY stream.
func (s *Server) upgrade(w http.ResponseWriter, r *http.Request, run service.AttachFunc) (any, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), UpgradeProto) {
		return nil, fmt.Errorf("%w: shell needs Upgrade: %s", service.ErrInvalid, UpgradeProto)
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("connection does not support hijacking")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + UpgradeProto + "\r\n\r\n")
	if err := rw.Flush(); err != nil {
		return hijacked, nil
	}
	// After a hijack the request context no longer ends with the client: a
	// failed read does it instead, so that a command stops when the CLI quits.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	code, err := run(ctx, &rawStream{r: rw.Reader, c: conn, gone: cancel})
	if err != nil {
		s.Log.Warn("attach ended with error", "err", err)
	}
	s.Log.Info("attach ended", "path", r.URL.Path, "exit", code)
	return hijacked, nil
}

type rawStream struct {
	r    *bufio.Reader
	c    interface{ Write([]byte) (int, error) }
	gone context.CancelFunc
}

func (s *rawStream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil {
		s.gone()
	}
	return n, err
}
func (s *rawStream) Write(p []byte) (int, error) { return s.c.Write(p) }

// maxHookBody is the largest event cotd reads. GitHub's pushes of many
// commits are the largest it gets.
const maxHookBody = 8 << 20

// HooksHandler serves /hooks/<id>, where GitHub and Slack post events. It
// carries no user: the service checks each request's signature.
func (s *Server) HooksHandler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /hooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"message": "the event is too large"})
			return
		}
		res := s.Svc.Hook(r.Context(), r.PathValue("id"), r.Header, body)
		s.Log.Info("hook", "status", res.Status)
		writeJSON(w, res.Status, res.Body)
	})
	return m
}
