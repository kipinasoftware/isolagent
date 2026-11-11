package egress

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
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
	go ServeGuest(ln, map[string]func(net.Conn, string){"proxy": func(c net.Conn, _ string) { p.ServeConn(c) }}, t.Logf)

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

// scriptListener returns its results in order, then net.ErrClosed.
type scriptListener struct {
	results []acceptResult
	net.Listener
}

type acceptResult struct {
	c   net.Conn
	err error
}

func (l *scriptListener) Accept() (net.Conn, error) {
	if len(l.results) == 0 {
		return nil, net.ErrClosed
	}
	r := l.results[0]
	l.results = l.results[1:]
	return r.c, r.err
}

// A failed Accept is one connection, not the end: the next one is still
// served, and the failure is logged. Only a closed listener stops it.
func TestServeGuestAcceptError(t *testing.T) {
	guest, host := net.Pipe()
	defer guest.Close()
	emfile := fmt.Errorf("accept: too many open files")
	ln := &scriptListener{results: []acceptResult{{nil, emfile}, {nil, emfile}, {host, nil}}}
	served := make(chan string, 1)
	var logged []string
	done := make(chan struct{})
	go func() {
		ServeGuest(ln, map[string]func(net.Conn, string){"tunnel": func(c net.Conn, arg string) { served <- arg; c.Close() }},
			func(format string, a ...any) { logged = append(logged, fmt.Sprintf(format, a...)) })
		close(done)
	}()
	fmt.Fprint(guest, "tunnel 5432\n")
	select {
	case arg := <-served:
		if arg != "5432" {
			t.Errorf("arg %q", arg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the connection after the failed accepts wasn't served")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("didn't return on a closed listener")
	}
	if len(logged) != 2 || !strings.Contains(logged[0], "too many open files") {
		t.Errorf("logged %q", logged)
	}
}
