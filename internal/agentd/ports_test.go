package agentd

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDialReachesOnlyOpenPortsWithTheToken(t *testing.T) {
	mgr, _ := NewManager("")
	srv := httptest.NewServer((&Server{Manager: mgr, Token: "tok"}).Handler())
	defer srv.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	open := func(token string, port int) (*http.Response, net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		fmt.Fprintf(c, "GET /v1/dial?port=%d HTTP/1.1\r\nHost: agent\r\nAuthorization: Bearer %s\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n", port, token)
		br := bufio.NewReader(c)
		res, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res, c, br
	}
	res, c, br := open("tok", port)
	if res.StatusCode != 101 {
		t.Fatalf("dial: %d", res.StatusCode)
	}
	fmt.Fprint(c, "hello\n")
	if s, _ := br.ReadString('\n'); s != "hello\n" {
		t.Fatalf("echoed %q", s)
	}
	// The end of input passes through, and so does the end of the answer.
	_ = c.(*net.TCPConn).CloseWrite()
	if _, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("not closed: %v", err)
	}
	ln.Close()
	for _, x := range []struct {
		token string
		port  int
		want  int
	}{{"wrong", port, 401}, {"tok", port, 502}, {"tok", 0, 400}, {"tok", 70000, 400}, {"tok", agentPort, 400}, {"tok", 3128, 400}} {
		if res, _, _ := open(x.token, x.port); res.StatusCode != x.want {
			t.Errorf("port %d with token %q: %d, want %d", x.port, x.token, res.StatusCode, x.want)
		}
	}
}

func TestListeningPorts(t *testing.T) {
	f := filepath.Join(t.TempDir(), "tcp")
	_ = os.WriteFile(f, []byte(`  sl  local_address rem_address   st
   0: 0100007F:0BB8 00000000:0000 0A 0
   1: 00000000:0BB8 00000000:0000 0A 0
   2: 00000000:0016 00000000:0000 0A 0
   3: 0100007F:1E15 00000000:0000 0A 0
   4: 0100007F:0C38 00000000:0000 0A 0
   5: 0100007F:1F90 0100007F:0BB8 01 0
   6: 00000000:0050 00000000:0000 0A 0
`), 0o600)
	if got := listening(f, "/does/not/exist"); !slices.Equal(got, []int{80, 3000}) {
		t.Fatalf("ports %v", got)
	}
}
