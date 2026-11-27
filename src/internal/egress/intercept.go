package egress

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// Injector adds credentials to requests for the hosts it applies to.
// *creds.Injector is one.
type Injector interface {
	Applies(host string) bool
	Inject(req *http.Request) (used string)
}

// intercept handles a CONNECT to a host whose requests may carry a
// credential: the gate does the TLS handshake itself with a certificate from
// its CA, reads each request, lets Inject swap placeholders for real tokens,
// and sends it on over a normally verified HTTPS connection to the real host.
// Only HTTP/1.1 is offered, which keeps this small.
func (p *Proxy) intercept(c net.Conn, br *bufio.Reader, host, rule string) {
	dest := net.JoinHostPort(host, "443")
	leaf, err := p.CA.Leaf(host)
	if err != nil {
		p.log(Entry{Verdict: "ERROR", Method: "CONNECT", Dest: dest, Rule: rule, Reason: err.Error()})
		writeStatus(c, http.StatusBadGateway, "isolagent: "+err.Error())
		return
	}
	p.log(Entry{Verdict: "ALLOW", Method: "CONNECT", Dest: dest, Rule: rule + "+credentials"})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	tc := tls.Server(bufferedConn{c, br}, &tls.Config{
		Certificates: []tls.Certificate{*leaf},
		NextProtos:   []string{"http/1.1"},
		MinVersion:   tls.VersionTLS12,
	})
	defer tc.Close()
	tc.SetDeadline(time.Now().Add(30 * time.Second))
	if err := tc.Handshake(); err != nil {
		p.log(Entry{Verdict: "ERROR", Method: "CONNECT", Dest: dest, Rule: rule, Reason: "TLS with the guest: " + err.Error()})
		return
	}
	tc.SetDeadline(time.Time{})

	upstream := &http.Transport{
		Proxy:              nil,
		DialContext:        p.dialNet,
		TLSClientConfig:    &tls.Config{RootCAs: p.UpstreamRoots, MinVersion: tls.VersionTLS12}, // verified as usual
		TLSNextProto:       map[string]func(string, *tls.Conn) http.RoundTripper{},              // no HTTP/2
		DisableCompression: true,
		IdleConnTimeout:    30 * time.Second,
	}
	defer upstream.CloseIdleConnections()
	rr := proto.NewRequestReader(tc)
	for {
		req, err := rr.ReadRequest()
		if err != nil {
			return
		}
		// The Host header must name the host the tunnel was opened for, or a
		// credential could be steered to another site through this connection.
		if h := strings.ToLower(hostOnly(req.Host)); h != host {
			p.log(Entry{Verdict: "DENY", Method: req.Method, Dest: dest, Reason: "Host header " + req.Host + " doesn't match the tunnel"})
			writeStatus(tc, http.StatusBadRequest, "isolagent egress: Host header doesn't match the tunnel's host")
			return
		}
		req.URL.Scheme, req.URL.Host, req.RequestURI = "https", host, ""
		for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
			req.Header.Del(h)
		}
		logRule := rule
		if used := p.Inject.Inject(req); used != "" {
			logRule = "credential:" + used
		}
		resp, err := upstream.RoundTrip(req)
		if err != nil {
			p.log(Entry{Verdict: "ERROR", Method: req.Method, Dest: dest, Rule: logRule, Reason: err.Error()})
			writeStatus(tc, http.StatusBadGateway, "isolagent: "+err.Error())
			return
		}
		p.log(Entry{Verdict: "ALLOW", Method: req.Method, Dest: dest, Rule: logRule})
		err = resp.Write(tc)
		resp.Body.Close()
		if err != nil || req.Close || resp.Close {
			return
		}
	}
}

// hostOnly drops a port from host[:port].
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}
