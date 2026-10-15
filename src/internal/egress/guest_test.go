package egress

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServeGuest(t *testing.T) {
	policy, _ := NewPolicy([]string{"allowed.test"}, "rules")
	log := &syncBuffer{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := &Proxy{Policy: policy, Log: log}
	go ServeGuest(ln, map[string]func(net.Conn, string){"proxy": func(c net.Conn, _ string) { p.ServeConn(c) }})

	dial := func(t *testing.T) net.Conn {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}

	// Header and request in one write: the bytes buffered after the header must reach the proxy.
	c := dial(t)
	fmt.Fprint(c, "proxy\nCONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 {
		t.Errorf("status %d, want 403 from the gate", resp.StatusCode)
	}
	if e := log.entries(t); len(e) != 1 || e[0].Dest != "example.com:443" {
		t.Errorf("log %+v", e)
	}

	// An unknown kind of connection is closed.
	c = dial(t)
	fmt.Fprint(c, "unknown 5432\n")
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("unknown header: read got %v, want EOF", err)
	}
}
