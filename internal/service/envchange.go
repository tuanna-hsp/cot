package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Agents read their session's environment and propose changes to it through
// cot's own MCP server in the sandbox. A proposal is a permission request:
// what the user approves is the change stored with it, which cotd applies as
// that user, so it needs their right to edit the environment.

// environmentInfo is what the agent of a session in x may know of its
// environment; nil if it has none.
func (s *Service) environmentInfo(ctx context.Context, owner *store.User, x *store.Sandbox) *proto.EnvironmentInfo {
	if x.EnvironmentID == "" {
		return nil
	}
	t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID)
	if err != nil {
		return nil
	}
	return &proto.EnvironmentInfo{Name: t.Name, SetupScript: t.SetupScript, StartupScript: t.StartupScript,
		EgressMode: t.EgressMode, EgressAllow: t.EgressAllow, AlwaysAllowed: s.AgentEgress(),
		Editable: authz.Can(owner, authz.EnvironmentEdit, s.environmentRes(t)) == nil}
}

// environmentChange returns the change that a permission request proposes,
// or nil for a request of the agent's own tools.
func (s *Service) environmentChange(ctx context.Context, sessionID, requestID string) (*proto.EnvironmentChange, error) {
	raw, err := s.Store.PermissionEvent(ctx, sessionID, proto.KindPermissionReq, requestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p proto.PermissionRequestedPayload
	if err := json.Unmarshal(raw, &p); err != nil || p.Environment == nil {
		return nil, nil
	}
	// Never apply a change the agent no longer waits for.
	if _, err := s.Store.PermissionEvent(ctx, sessionID, proto.KindPermissionRes, requestID); !errors.Is(err, store.ErrNotFound) {
		if err != nil {
			return nil, err
		}
		return nil, invalid("this request was already answered or cancelled")
	}
	return p.Environment, nil
}

// answerEnvironmentChange applies an approved change and returns the answer
// for the agent. The error is also for the user.
func (s *Service) answerEnvironmentChange(ctx context.Context, actor *store.User, e *store.Session, x *store.Sandbox, c *proto.EnvironmentChange, req proto.PermissionReq) (proto.PermissionReq, error) {
	if req.OptionID != proto.OptionApply {
		return req, nil
	}
	msg, err := s.applyEnvironmentChange(ctx, actor, e, x, c)
	if err != nil {
		if !errors.Is(err, ErrInvalid) && !errors.Is(err, authz.ErrDenied) && !errors.Is(err, store.ErrNotFound) {
			return req, err // perhaps passing: the request stays open
		}
		req.OptionID = proto.OptionReject
		req.Message = fmt.Sprintf("The user approved the change, but Cot could not apply it: %s. Nothing changed.", strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		return req, err
	}
	req.Message = msg
	req.Environment = s.environmentInfo(ctx, actor, x)
	return req, nil
}

func (s *Service) applyEnvironmentChange(ctx context.Context, actor *store.User, e *store.Session, x *store.Sandbox, c *proto.EnvironmentChange) (string, error) {
	t, err := s.Store.GetEnvironment(ctx, x.EnvironmentID)
	if err != nil {
		return "", invalid("this session's environment no longer exists")
	}
	if c.Environment != t.Name {
		return "", invalid("the agent asked to change the environment %s, but this session's is %s", c.Environment, t.Name)
	}
	if err := authz.Can(actor, authz.EnvironmentEdit, s.environmentRes(t)); err != nil {
		return "", err
	}
	// Check all of it before changing any of it.
	scripts := EnvironmentReq{SetupScript: c.SetupScript, StartupScript: c.StartupScript}
	if err := scripts.check(); err != nil {
		return "", err
	}
	net := EgressReq{Mode: t.EgressMode, Allow: t.EgressAllow}
	if c.EgressMode != nil {
		net.Mode = *c.EgressMode
	}
	if c.EgressAllow != nil {
		net.Allow = *c.EgressAllow
	}
	if c.EgressMode != nil || c.EgressAllow != nil {
		if net.Mode != store.EgressOpen && net.Mode != store.EgressAllowlist {
			return "", invalid("the egress mode must be %q or %q", store.EgressOpen, store.EgressAllowlist)
		}
		if _, err := egress.Normalize(net.Allow); err != nil {
			return "", invalid("%v", err)
		}
	}
	var done []string
	if c.SetupScript != nil || c.StartupScript != nil {
		if _, err := s.UpdateEnvironment(ctx, actor, t.Name, scripts); err != nil {
			return "", err
		}
		if c.SetupScript != nil {
			done = append(done, "The new setup script is built when the next session of this environment starts; this sandbox keeps the software it has, so install what you need now here as well.")
		}
		if c.StartupScript != nil {
			done = append(done, "The new startup script runs from the next start of a session.")
		}
	}
	if c.EgressMode != nil || c.EgressAllow != nil {
		if _, err := s.SetEgress(ctx, actor, t.Name, net); err != nil {
			return "", err
		}
		done = append(done, "The new network access applies when a sandbox of this environment next starts; this one keeps its current access until then.")
	}
	s.Audit.Record(ctx, actor.ID, "environment.agent_change", "environment", t.Name, map[string]any{
		"session": e.ID, "setup_script": c.SetupScript != nil, "startup_script": c.StartupScript != nil,
		"egress": c.EgressMode != nil || c.EgressAllow != nil})
	return fmt.Sprintf("The user approved the change and Cot applied it to the environment %s. %s", t.Name, strings.Join(done, " ")), nil
}
