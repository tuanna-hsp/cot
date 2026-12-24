package agentd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/proto"
)

// agentPort is where the agent itself listens (the driver's AgentPort).
const agentPort = 7701

// reserved are cot's own ports in the sandbox: never previewed.
func reserved(port int) bool { return port == agentPort || port == egress.Port }

func (s *Server) portRoutes(mux *http.ServeMux, auth func(func(http.ResponseWriter, *http.Request)) http.HandlerFunc) {
	mux.HandleFunc("GET /v1/ports", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, proto.PortsInfo{Ports: listening("/proc/net/tcp", "/proc/net/tcp6")})
	}))
	mux.HandleFunc("GET /v1/dial", auth(dial))
}

// dial turns the request's connection into one to a port of the sandbox's
// loopback, which is the only address it reaches.
func dial(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil || port < 1 || port > 65535 || reserved(port) {
		writeErr(w, http.StatusBadRequest, errors.New("not a port that can be opened"))
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	up, err := d.DialContext(r.Context(), "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		// Node resolves localhost to ::1 on many systems.
		var err6 error
		if up, err6 = d.DialContext(r.Context(), "tcp", fmt.Sprintf("[::1]:%d", port)); err6 != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("nothing answers on port %d", port))
			return
		}
	}
	defer up.Close()
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+proto.DialUpgrade+"\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, rw.Reader); closeWrite(up); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, up); closeWrite(conn); done <- struct{}{} }()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	} else {
		_ = c.Close()
	}
}

// listening reads the listening ports from files like /proc/net/tcp.
func listening(files ...string) []int {
	out := []int{}
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			x := strings.Fields(sc.Text())
			if len(x) < 4 || x[3] != "0A" { // TCP_LISTEN
				continue
			}
			_, hex, _ := strings.Cut(x[1], ":")
			p, err := strconv.ParseUint(hex, 16, 16)
			// The system's own services, such as SSH and DNS, are below 1024.
			if err != nil || (p < 1024 && p != 80) || reserved(int(p)) || slices.Contains(out, int(p)) {
				continue
			}
			out = append(out, int(p))
		}
		f.Close()
	}
	slices.Sort(out)
	return out
}
