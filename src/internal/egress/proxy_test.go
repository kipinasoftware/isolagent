package egress

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a log the proxy writes from several goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) entries(t *testing.T) []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Entry
	for _, line := range strings.Split(strings.TrimSpace(s.b.String()), "\n") {
		if line == "" {
			continue
		}
		e, err := ParseEntry(line)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// testProxy starts the proxy on a local port, with "allowed.test" allowed
// and dials sent to local stand-ins: :443 to a TCP echo server, :80 to web.
func testProxy(t *testing.T, web *httptest.Server) (addr string, log *syncBuffer) {
	t.Helper()
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	deadAddr := closed.Addr().String()
	closed.Close() // nothing listens here any more

	policy, _ := NewPolicy([]string{"allowed.test", ".dead.test"}, "rules")
	log = &syncBuffer{}
	p := &Proxy{Policy: policy, Log: log, Dial: func(ctx context.Context, network, a string) (net.Conn, error) {
		target := map[string]string{"allowed.test:443": echo.Addr().String(), "x.dead.test:443": deadAddr}[a]
		if a == "allowed.test:80" && web != nil {
			target = web.Listener.Addr().String()
		}
		if target == "" {
			return nil, fmt.Errorf("test dial: unexpected %s", a)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, target)
	}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.ServeConn(c)
		}
	}()
	return ln.Addr().String(), log
}

// connect sends a CONNECT and returns the status line and the connection.
func connect(t *testing.T, proxy, dest string) (string, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dest, dest)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(body))), c, br
	}
	return "200", c, br
}

func TestProxyConnect(t *testing.T) {
	proxy, log := testProxy(t, nil)
	status, c, br := connect(t, proxy, "allowed.test:443")
	if status != "200" {
		t.Fatalf("got %s", status)
	}
	fmt.Fprint(c, "ping\n")
	if line, _ := br.ReadString('\n'); line != "ping\n" {
		t.Errorf("tunnel echoed %q", line)
	}
	e := log.entries(t)
	if len(e) != 1 || e[0].Verdict != "ALLOW" || e[0].Method != "CONNECT" || e[0].Dest != "allowed.test:443" || e[0].Rule != "allowed.test" {
		t.Errorf("log %+v", e)
	}
}

// refused is how the OS words a refused connection.
var refused = map[bool]string{false: "connection refused", true: "actively refused"}[runtime.GOOS == "windows"]

func TestProxyConnectRefused(t *testing.T) {
	tests := []struct {
		dest, status, verdict, reason string
	}{
		{"example.com:443", "403", "DENY", "no rule matches example.com"},
		{"allowed.test:22", "403", "DENY", "only go to port 443, not 22"},
		{"1.1.1.1:443", "403", "DENY", "IP addresses"},
		{"x.dead.test:443", "502", "ERROR", refused}, // allowed, but nothing answers
	}
	for _, tt := range tests {
		t.Run(tt.dest, func(t *testing.T) {
			proxy, log := testProxy(t, nil)
			status, _, _ := connect(t, proxy, tt.dest)
			if !strings.HasPrefix(status, tt.status) || !strings.Contains(status, tt.reason) {
				t.Errorf("got %q, want %s with %q in the body", status, tt.status, tt.reason)
			}
			e := log.entries(t)
			if len(e) != 1 || e[0].Verdict != tt.verdict || !strings.Contains(e[0].Reason, tt.reason) || e[0].Dest != tt.dest {
				t.Errorf("log %+v", e)
			}
		})
	}
}

func TestProxyPlainHTTP(t *testing.T) {
	var mu sync.Mutex
	var seen []*http.Request
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r)
		mu.Unlock()
		fmt.Fprintf(w, "hello from %s", r.URL.Path)
	}))
	defer web.Close()
	proxy, log := testProxy(t, web)
	u, _ := url.Parse("http://" + proxy)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}

	for _, path := range []string{"/one", "/two"} { // two requests: the connection is kept for the second
		resp, err := client.Get("http://allowed.test" + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(body) != "hello from "+path {
			t.Errorf("GET %s: %d %q", path, resp.StatusCode, body)
		}
	}
	mu.Lock()
	for _, r := range seen {
		for _, h := range []string{"Via", "X-Forwarded-For", "Proxy-Connection", "Forwarded"} {
			if r.Header.Get(h) != "" {
				t.Errorf("the destination saw %s: %s", h, r.Header.Get(h))
			}
		}
	}
	mu.Unlock()

	resp, err := client.Get("http://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(body), "no rule matches example.com") {
		t.Errorf("denied GET: %d %q", resp.StatusCode, body)
	}

	var got []string
	for _, e := range log.entries(t) {
		got = append(got, e.Verdict+" "+e.Method+" "+e.Dest)
	}
	if want := "ALLOW GET allowed.test:80,ALLOW GET allowed.test:80,DENY GET example.com:80"; strings.Join(got, ",") != want {
		t.Errorf("log %q, want %q", got, want)
	}
}

func TestProxyRejectsNonProxyRequests(t *testing.T) {
	proxy, log := testProxy(t, nil)
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "GET /path HTTP/1.1\r\nHost: allowed.test\r\n\r\n") // origin form: not meant for a proxy
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Errorf("status %d", resp.StatusCode)
	}
	if e := log.entries(t); len(e) != 1 || e[0].Verdict != "DENY" {
		t.Errorf("log %+v", e)
	}
}

func TestLogLineRoundTrip(t *testing.T) {
	ts := time.Date(2026, 10, 11, 12, 0, 0, 123e6, time.UTC)
	for _, e := range []Entry{
		{Time: ts, Verdict: "ALLOW", Method: "CONNECT", Dest: "api.github.com:443", Rule: ".github.com"},
		{Time: ts, Verdict: "DENY", Method: "GET", Dest: "example.com:80", Reason: `no rule matches "example.com" (quoted)`},
		{Time: ts, Verdict: "ERROR", Method: "CONNECT", Dest: "x.github.com:443", Rule: ".github.com", Reason: "dial tcp: lookup x.github.com: no such host"},
	} {
		line := e.Format()
		back, err := ParseEntry(line)
		if err != nil || back != e {
			t.Errorf("round trip of %q:\n got  %+v %v\n want %+v", line, back, err, e)
		}
	}
	if line := (Entry{Time: ts, Verdict: "DENY", Method: "CONNECT", Dest: "e.com:443", Reason: "x"}).Format(); line != `2026-10-11T12:00:00.123Z DENY  CONNECT e.com:443 reason="x"` {
		t.Errorf("format %q", line)
	}
}

func TestProxyTunnel(t *testing.T) {
	echo, _ := net.Listen("tcp", "127.0.0.1:0")
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	log := &syncBuffer{}
	var dialed string
	p := &Proxy{Log: log, TunnelPorts: map[int]bool{55432: true}, Dial: func(ctx context.Context, n, a string) (net.Conn, error) {
		dialed = a
		var d net.Dialer
		return d.DialContext(ctx, n, echo.Addr().String())
	}}

	host, guest := net.Pipe()
	go p.ServeTunnel(host, "55432")
	guest.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(guest, "SELECT 1\n")
	if line, _ := bufio.NewReader(guest).ReadString('\n'); line != "SELECT 1\n" {
		t.Errorf("tunnel echoed %q", line)
	}
	guest.Close()
	if dialed != "localhost:55432" {
		t.Errorf("dialed %s, want the Mac's localhost:55432", dialed)
	}

	// A port that isn't configured: refused, never dialed.
	dialed = ""
	host, guest = net.Pipe()
	done := make(chan struct{})
	go func() { p.ServeTunnel(host, "22"); close(done) }()
	<-done
	guest.Close()
	if dialed != "" {
		t.Errorf("dialed %s for an unconfigured port", dialed)
	}
	e := log.entries(t)
	if len(e) != 2 || e[0].Verdict != "ALLOW" || e[0].Method != "TUNNEL" || e[0].Rule != "tunnel_ports" ||
		e[1].Verdict != "DENY" || e[1].Dest != "localhost:22" || !strings.Contains(e[1].Reason, "tunnel_ports") {
		t.Errorf("log %+v", e)
	}
}

// The zoned-literal trick end to end: refused, and never dialed.
func TestProxyRefusesZonedLiteral(t *testing.T) {
	proxy, log := testProxy(t, nil) // its Dial fails the test's unexpected targets
	status, _, _ := connect(t, proxy, "[::ffff:127.0.0.1%25.dead.test]:443")
	if !strings.HasPrefix(status, "403") || !strings.Contains(status, "not a host name") {
		t.Errorf("got %q, want 403 not a host name", status)
	}
	if e := log.entries(t); len(e) != 1 || e[0].Verdict != "DENY" {
		t.Errorf("log %+v", e)
	}
}

// A guest picks the tunnel header's port text freely. A bad one is denied,
// and its bytes reach the log escaped: the log is printed to terminals, and
// raw control characters could hide lines from whoever reads it.
func TestTunnelLogEscapesGuestBytes(t *testing.T) {
	log := &syncBuffer{}
	p := &Proxy{Log: log, TunnelPorts: map[int]bool{5432: true}}
	a, b := net.Pipe()
	defer b.Close()
	go p.ServeTunnel(a, "1\x1b[1A\x1b[2K\rx rule=fake \\")
	io.ReadAll(b)
	line := log.b.String()
	if strings.ContainsAny(line, "\x1b\r") || strings.Contains(line, " rule=fake") {
		t.Errorf("raw guest bytes in the log line: %q", line)
	}
	e := log.entries(t)
	if len(e) != 1 || e[0].Verdict != "DENY" || e[0].Rule != "" || !strings.Contains(e[0].Dest, `\x1b[1A`) {
		t.Errorf("entries %+v", e)
	}
}

// Ordinary values are written as before.
func TestFieldLeavesOrdinaryValues(t *testing.T) {
	for _, s := range []string{"api.github.com:443", "CONNECT", ".github.com", "localhost:5432", "bücher.example:443"} {
		if got := field(s); got != s {
			t.Errorf("field(%q) = %q", s, got)
		}
	}
}

// A guest that never ends its request line gets its connection closed once
// the head passes the cap, instead of growing the host's memory (issue #22).
func TestProxyClosesEndlessRequestLine(t *testing.T) {
	p := &Proxy{Log: io.Discard}
	host, guest := net.Pipe()
	done := make(chan struct{})
	go func() { p.ServeConn(host); close(done) }()
	guest.SetDeadline(time.Now().Add(5 * time.Second))
	chunk := bytes.Repeat([]byte("a"), 64<<10)
	io.WriteString(guest, "GET ")
	sent := 4
	var err error
	for sent < 4<<20 && err == nil {
		var n int
		n, err = guest.Write(chunk)
		sent += n
	}
	if err == nil {
		t.Fatalf("the proxy still read after %d bytes of one request line", sent)
	}
	<-done
}
