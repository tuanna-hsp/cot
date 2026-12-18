// Command cot-agent runs inside every Environment and Sandbox. It listens on
// loopback only (127.0.0.1:7701) so the sandbox exposes no network service;
// the runner reaches it through an Incus proxy device that publishes it as a
// Unix socket on the host.
//
// It reports health and, in sandboxes, runs ACP harness sessions (package
// agentd). Every call except /healthz and /v1/tool needs the per-sandbox bearer token
// from proto.AgentTokenPath, which cotd writes before the first boot.
// /v1/tool serves `cot-agent mcp` with a token of one session.
//
// `cot-agent acp-echo` runs a scripted ACP agent for tests and demos.
// `cot-agent mcp` is cot's own MCP server, which agents use to read and
// propose changes to their environment (see agentd.ServeMCP).
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp/echo"
	"github.com/tuanna-hsp/cot/internal/agentd"
	"github.com/tuanna-hsp/cot/internal/proto"
)

var started = time.Now()

// version is set with -ldflags "-X main.version=..."
var version = "dev"

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "acp-echo" {
		delay := 40 * time.Millisecond
		if d, err := time.ParseDuration(os.Getenv("COT_ECHO_DELAY")); err == nil {
			delay = d
		}
		if err := echo.Serve(os.Stdin, os.Stdout, delay); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		// cot's own MCP server, which the harness starts as the session's user.
		if err := agentd.ServeMCP(os.Stdin, os.Stdout, os.Getenv("COT_AGENT_ADDR"), os.Getenv("COT_TOOL_TOKEN"), version); err != nil {
			log.Fatal(err)
		}
		return
	}

	addr := os.Getenv("COT_AGENT_ADDR")
	if addr == "" {
		addr = "127.0.0.1:7701"
	}
	dir := os.Getenv("COT_AGENT_STATE")
	if dir == "" {
		dir = "/var/lib/cot-agent/sessions"
	}
	mgr, err := agentd.NewManager(dir)
	if err != nil {
		log.Fatalf("sessions: %v", err)
	}
	mgr.ToolAddr = addr
	srv := &agentd.Server{Manager: mgr, Token: readTrim(proto.AgentTokenPath), Version: version}
	if srv.Token == "" {
		log.Printf("no agent token at %s: session API disabled (environments have none)", proto.AgentTokenPath)
	}

	mux := http.NewServeMux()
	api := srv.Handler()
	mux.Handle("/v1/", api)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		host, _ := os.Hostname()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":          true,
			"hostname":    host,
			"machine_id":  readTrim("/etc/machine-id"),
			"boot_id":     readTrim("/proc/sys/kernel/random/boot_id"),
			"agent_up_ms": time.Since(started).Milliseconds(),
			"version":     version,
			"sessions":    srv.Token != "",
		})
	})

	hs := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		mgr.StopAll()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Printf("cot-agent %s listening on %s", version, addr)
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
