// Command twinbox-agent runs inside every Template and Sandbox. In Milestone 1
// it only reports health; ACP sessions and PTYs arrive in Milestone 2. It
// listens on loopback only (127.0.0.1:7701) so the sandbox exposes no
// network service; the runner reaches it through an Incus proxy device that
// publishes it as a Unix socket on the host.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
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
	addr := os.Getenv("TWINBOX_AGENT_ADDR")
	if addr == "" {
		addr = "127.0.0.1:7701"
	}

	mux := http.NewServeMux()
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
		})
	})

	log.Printf("twinbox-agent listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
