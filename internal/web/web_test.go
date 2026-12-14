package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuards(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	hooks := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) })
	h := Handler(Config{API: api, Hooks: hooks, Port: "7780", Hosts: []string{"devbox:7780"}})
	cases := []struct {
		name, method, host, path string
		hdr                      map[string]string
		want                     int
	}{
		{"get ok", "GET", "localhost:7780", "/api/v1/whoami", nil, 200},
		{"alias host", "GET", "devbox:7780", "/api/v1/whoami", nil, 200},
		{"rebinding host", "GET", "evil.example:7780", "/api/v1/whoami", nil, 421},
		{"wrong port", "GET", "localhost:80", "/api/v1/whoami", nil, 421},
		{"post needs header", "POST", "localhost:7780", "/api/v1/sandboxes", nil, 403},
		{"post with header", "POST", "localhost:7780", "/api/v1/sandboxes", map[string]string{RequestHeader: "1"}, 200},
		{"cross origin", "POST", "localhost:7780", "/api/v1/sandboxes", map[string]string{RequestHeader: "1", "Origin": "http://evil.example"}, 403},
		{"cross origin ws", "GET", "localhost:7780", "/api/v1/sandboxes/x/terminal", map[string]string{"Origin": "http://evil.example"}, 403},
		{"same origin ws", "GET", "localhost:7780", "/api/v1/sandboxes/x/terminal", map[string]string{"Origin": "http://localhost:7780"}, 200},
		{"cross-site fetch", "GET", "localhost:7780", "/api/v1/whoami", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"ui", "GET", "127.0.0.1:7780", "/sandboxes/x", nil, 200},
		// GitHub and Slack post from their own hosts, through a proxy.
		{"hook", "POST", "cot.example.com", "/hooks/h1", map[string]string{"Origin": "https://github.com"}, 202},
		{"api through the hook host", "POST", "cot.example.com", "/api/v1/sandboxes", map[string]string{RequestHeader: "1"}, 421},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "http://"+c.host+c.path, nil)
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, w.Code, c.want, w.Body.String())
		}
	}
}
