package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/keycheck"
)

func TestKeysAreCheckedWhenSaved(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	valid := map[string]bool{"Bearer sk-good": true}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !valid[r.Header.Get("Authorization")] {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer api.Close()
	e.svc.Keys = keycheck.Checker{OpenAI: api.URL, Gemini: "http://127.0.0.1:1"}

	c, err := e.svc.SetToken(ctx, e.alice, "openai", "sk-good", "")
	if err != nil || c.Status != "ok" || c.LastVerifiedAt == "" {
		t.Fatalf("accepted key: %+v %v", c, err)
	}
	// A rejected key is not saved, and the error does not repeat it.
	if _, err := e.svc.SetToken(ctx, e.alice, "openai", "sk-typo", ""); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "sk-typo") {
		t.Fatalf("rejected key: %v", err)
	}
	if b, _ := e.fr.ReadVaultFile(ctx, "alice", "openai", "token"); strings.TrimSpace(string(b)) != "sk-good" {
		t.Fatalf("the rejected key replaced the good one: %q", b)
	}
	// Google cannot be reached: saved, but not checked.
	if c, err := e.svc.SetToken(ctx, e.alice, "gemini", "AIza-x", ""); err != nil || c.Status != "unverified" {
		t.Fatalf("unreachable provider: %+v %v", c, err)
	}

	// The key is revoked later; checking again says so.
	valid["Bearer sk-good"] = false
	if c, err := e.svc.CheckAuth(ctx, e.alice, "openai"); err != nil || c.Status != "error" {
		t.Fatalf("check after revoking: %+v %v", c, err)
	}
	if _, err := e.svc.CheckAuth(ctx, e.alice, "gemini"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("check of an unreachable provider: %v", err)
	}
	if _, err := e.svc.CheckAuth(ctx, e.alice, "claude"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("check of a key Cot cannot check: %v", err)
	}
	// Each user checks only their own.
	if _, err := e.svc.CheckAuth(ctx, e.bob, "openai"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bob checked alice's key: %v", err)
	}
}
