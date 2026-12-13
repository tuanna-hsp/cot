package keycheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization") + r.Header.Get("x-goog-api-key")
		switch {
		case r.URL.RawQuery != "":
			t.Errorf("key in the URL: %s", r.URL)
		case got == "Bearer good" || got == "good":
			w.Write([]byte(`{"data":[]}`))
		case got == "Bearer busy" || got == "busy":
			w.WriteHeader(http.StatusTooManyRequests)
		case r.URL.Path == "/v1beta/models":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	c := Checker{OpenAI: srv.URL, Gemini: srv.URL}
	ctx := context.Background()
	for _, tc := range []struct {
		id, key string
		want    Result
	}{
		{"openai", "good", Accepted}, {"openai", "bad", Rejected}, {"openai", "busy", Unknown},
		{"gemini", "good", Accepted}, {"gemini", "bad", Rejected}, {"gemini", "busy", Unknown},
		{"cursor", "good", Unknown},
	} {
		if got := c.Check(ctx, tc.id, tc.key); got != tc.want {
			t.Errorf("%s %s: got %v, want %v", tc.id, tc.key, got, tc.want)
		}
	}
	if (Checker{OpenAI: "http://127.0.0.1:1"}).Check(ctx, "openai", "good") != Unknown {
		t.Error("an unreachable provider must not reject the key")
	}
}
