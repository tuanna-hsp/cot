package auth

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// TCPConnContext identifies callers on the loopback web listener: the kernel
// records which uid owns every TCP socket, so the owner of the client end of
// a loopback connection is the local user (a local browser, or the user's
// sshd for `ssh -L`). Non-loopback connections get no identity.
func TCPConnContext(ctx context.Context, c net.Conn) context.Context {
	local, lok := c.LocalAddr().(*net.TCPAddr)
	remote, rok := c.RemoteAddr().(*net.TCPAddr)
	if !lok || !rok || !remote.IP.IsLoopback() {
		return ctx
	}
	uid, err := loopbackUID(remote.AddrPort(), local.AddrPort())
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, peerKey, Peer{UID: uid, PID: -1, OK: true})
}

// loopbackUID finds the uid owning the socket bound to client and connected
// to server.
func loopbackUID(client, server netip.AddrPort) (int, error) {
	files := []string{"/proc/net/tcp", "/proc/net/tcp6"}
	for _, f := range files {
		uid, err := scanProcNet(f, client, server)
		if err == nil {
			return uid, nil
		}
	}
	return -1, fmt.Errorf("no socket %s -> %s", client, server)
}

func scanProcNet(path string, client, server netip.AddrPort) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return -1, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 {
			continue
		}
		l, err1 := parseProcAddr(fields[1])
		r, err2 := parseProcAddr(fields[2])
		if err1 != nil || err2 != nil {
			continue
		}
		if sameEndpoint(l, client) && sameEndpoint(r, server) {
			return strconv.Atoi(fields[7])
		}
	}
	return -1, fmt.Errorf("not found in %s", path)
}

func sameEndpoint(a, b netip.AddrPort) bool {
	return a.Port() == b.Port() && a.Addr().Unmap() == b.Addr().Unmap()
}

// parseProcAddr parses "0100007F:1F90" (IPv4) or a 32-hex-digit IPv6 form.
// Addresses are stored as 32-bit words in host (little-endian) byte order.
func parseProcAddr(s string) (netip.AddrPort, error) {
	hexIP, hexPort, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("bad address %q", s)
	}
	raw, err := hex.DecodeString(hexIP)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, fmt.Errorf("bad address %q", s)
	}
	for i := 0; i < len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	port, err := strconv.ParseUint(hexPort, 16, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	addr, _ := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(addr, uint16(port)), nil
}
