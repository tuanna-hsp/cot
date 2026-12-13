// Package keycheck asks a provider whether it accepts an API key, with a
// request that costs nothing. Keys are only sent to the provider's own host.
package keycheck

import (
	"context"
	"io"
	"net/http"
	"time"
)

// Result is what the provider said.
type Result int

const (
	Unknown Result = iota // no check for this key, or the provider could not be reached
	Accepted
	Rejected
)

// Checker holds the providers' addresses; tests point them elsewhere.
type Checker struct {
	OpenAI string // default https://api.openai.com
	Gemini string // default https://generativelanguage.googleapis.com
	HTTP   *http.Client
}

// Checks reports whether Check knows the harness's key.
func Checks(harnessID string) bool { return harnessID == "openai" || harnessID == "gemini" }

// Check lists the provider's models with the key.
func (c Checker) Check(ctx context.Context, harnessID, key string) Result {
	var url, header, value string
	switch harnessID {
	case "openai":
		url, header, value = or(c.OpenAI, "https://api.openai.com")+"/v1/models", "Authorization", "Bearer "+key
	case "gemini":
		// The header, not ?key=, so the key stays out of URLs and their logs.
		url, header, value = or(c.Gemini, "https://generativelanguage.googleapis.com")+"/v1beta/models", "x-goog-api-key", key
	default:
		return Unknown
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Unknown
	}
	req.Header.Set(header, value)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return Unknown
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	switch {
	case res.StatusCode < 300:
		return Accepted
	// Gemini answers a bad key with 400 API_KEY_INVALID.
	case res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden,
		harnessID == "gemini" && res.StatusCode == http.StatusBadRequest:
		return Rejected
	}
	return Unknown // rate limits and outages say nothing about the key
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
