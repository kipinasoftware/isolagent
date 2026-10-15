package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeInjector applies to example.com and swaps PLACEHOLDER for REAL.
type fakeInjector struct{}

func (fakeInjector) Applies(host string) bool { return host == "example.com" }
func (fakeInjector) Inject(req *http.Request) string {
	a := req.Header.Get("Authorization")
	if !strings.Contains(a, "PLACEHOLDER") {
		return ""
	}
	req.Header.Set("Authorization", strings.ReplaceAll(a, "PLACEHOLDER", "REAL"))
	return "fake"
}

// interceptProxy runs a gate with a CA for example.com in front of a TLS
// test server standing in for the real example.com.
func interceptProxy(t *testing.T, handler http.HandlerFunc) (proxyAddr string, ca *CA, log *syncBuffer) {
	t.Helper()
	proxyAddr, ca, log, _ = interceptProxyServing(t, handler, (*Proxy).ServeConn)
	return
}

// interceptProxyServing is interceptProxy with the connection handler to use,
// ServeConn or ServePlain. It also returns the upstream's own certificate.
func interceptProxyServing(t *testing.T, handler http.HandlerFunc, serve func(*Proxy, net.Conn)) (proxyAddr string, ca *CA, log *syncBuffer, upstreamCert *x509.Certificate) {
	t.Helper()
	upstream := httptest.NewTLSServer(handler) // its certificate covers example.com
	t.Cleanup(upstream.Close)
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	ca, err := LoadOrCreateCA(t.TempDir(), []string{"example.com"})
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := NewPolicy([]string{"example.com", "allowed.test"}, "rules")
	log = &syncBuffer{}
	echo, _ := net.Listen("tcp", "127.0.0.1:0")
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
	p := &Proxy{Policy: policy, Log: log, CA: ca, Inject: fakeInjector{}, UpstreamRoots: roots,
		Dial: func(ctx context.Context, n, a string) (net.Conn, error) {
			target := map[string]string{"example.com:443": upstream.Listener.Addr().String(), "allowed.test:443": echo.Addr().String()}[a]
			var d net.Dialer
			return d.DialContext(ctx, n, target)
		}}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(p, c)
		}
	}()
	return ln.Addr().String(), ca, log, upstream.Certificate()
}

// tlsThroughProxy opens a CONNECT tunnel and a TLS session that trusts only ca.
func tlsThroughProxy(t *testing.T, proxy string, ca *CA, host string) *tls.Conn {
	t.Helper()
	status, c, br := connect(t, proxy, host+":443")
	if status != "200" {
		t.Fatalf("CONNECT: %s", status)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	tc := tls.Client(bufferedConn{c, br}, &tls.Config{ServerName: host, RootCAs: roots})
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err != nil {
		t.Fatalf("TLS through the gate: %v", err)
	}
	return tc
}

func TestInterceptInjects(t *testing.T) {
	var gotAuth, gotHost string
	proxy, ca, log := interceptProxy(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotHost = r.Header.Get("Authorization"), r.Host
		fmt.Fprint(w, "hello from upstream")
	})
	tc := tlsThroughProxy(t, proxy, ca, "example.com")
	defer tc.Close()
	br := bufio.NewReader(tc)
	for i := range 2 { // two requests on one connection
		fmt.Fprintf(tc, "GET /user HTTP/1.1\r\nHost: example.com\r\nAuthorization: token PLACEHOLDER\r\n\r\n")
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || string(body) != "hello from upstream" {
			t.Errorf("request %d: %d %q", i, resp.StatusCode, body)
		}
	}
	if gotAuth != "token REAL" || gotHost != "example.com" {
		t.Errorf("upstream got Authorization %q Host %q; want the real token", gotAuth, gotHost)
	}
	var lines []string
	for _, e := range log.entries(t) {
		lines = append(lines, e.Verdict+" "+e.Method+" "+e.Rule)
	}
	if want := "ALLOW CONNECT example.com+credentials,ALLOW GET credential:fake,ALLOW GET credential:fake"; strings.Join(lines, ",") != want {
		t.Errorf("log %q, want %q", lines, want)
	}
	if strings.Contains(fmt.Sprint(log.entries(t)), "REAL") {
		t.Error("the token appears in the log")
	}
}

func TestInterceptRefusesOtherHost(t *testing.T) {
	called := false
	proxy, ca, log := interceptProxy(t, func(w http.ResponseWriter, r *http.Request) { called = true })
	tc := tlsThroughProxy(t, proxy, ca, "example.com")
	defer tc.Close()
	fmt.Fprintf(tc, "GET / HTTP/1.1\r\nHost: evil.test\r\nAuthorization: token PLACEHOLDER\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 || called {
		t.Errorf("status %d, upstream called %v", resp.StatusCode, called)
	}
	if e := log.entries(t); e[len(e)-1].Verdict != "DENY" || !strings.Contains(e[len(e)-1].Reason, "evil.test") {
		t.Errorf("log %+v", e)
	}
}

// A host the injector doesn't apply to stays an end-to-end tunnel: the gate
// copies bytes and never sees inside.
func TestInterceptLeavesOthersBlind(t *testing.T) {
	proxy, _, log := interceptProxy(t, func(w http.ResponseWriter, r *http.Request) {})
	status, c, br := connect(t, proxy, "allowed.test:443")
	if status != "200" {
		t.Fatal(status)
	}
	fmt.Fprint(c, "raw bytes, not TLS\n")
	if line, _ := br.ReadString('\n'); line != "raw bytes, not TLS\n" {
		t.Errorf("tunnel echoed %q", line)
	}
	if e := log.entries(t); len(e) != 1 || e[0].Rule != "allowed.test" {
		t.Errorf("log %+v", e)
	}
}

// A container's connection (ServePlain) to a credential host is not
// intercepted: the upstream's own certificate comes through, isolagent's CA
// doesn't, and the Authorization header reaches upstream untouched.
func TestPlainDoesNotIntercept(t *testing.T) {
	var gotAuth string
	proxy, ca, log, upstreamCert := interceptProxyServing(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, "hello from upstream")
	}, (*Proxy).ServePlain)

	// Trusting only isolagent's CA, the handshake must fail: nobody re-signed example.com.
	status, c, br := connect(t, proxy, "example.com:443")
	if status != "200" {
		t.Fatalf("CONNECT: %s", status)
	}
	caRoots := x509.NewCertPool()
	caRoots.AddCert(ca.cert)
	tc := tls.Client(bufferedConn{c, br}, &tls.Config{ServerName: "example.com", RootCAs: caRoots})
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err == nil {
		t.Error("the plain route presented isolagent's CA")
	}
	c.Close()

	// Trusting the upstream, it's end to end, and the placeholder is not swapped.
	status, c, br = connect(t, proxy, "example.com:443")
	if status != "200" {
		t.Fatalf("CONNECT: %s", status)
	}
	defer c.Close()
	upRoots := x509.NewCertPool()
	upRoots.AddCert(upstreamCert)
	tc = tls.Client(bufferedConn{c, br}, &tls.Config{ServerName: "example.com", RootCAs: upRoots})
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err != nil {
		t.Fatalf("end-to-end TLS through the plain route: %v", err)
	}
	fmt.Fprintf(tc, "GET /user HTTP/1.1\r\nHost: example.com\r\nAuthorization: token PLACEHOLDER\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || gotAuth != "token PLACEHOLDER" {
		t.Errorf("status %d, upstream saw Authorization %q, want the placeholder untouched", resp.StatusCode, gotAuth)
	}
	for _, e := range log.entries(t) {
		if strings.Contains(e.Rule, "credentials") || strings.Contains(e.Rule, "credential:") {
			t.Errorf("the log says a plain connection was intercepted: %+v", e)
		}
	}
}
