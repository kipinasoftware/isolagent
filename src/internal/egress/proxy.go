package egress

import (
	"bufio"
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

const dialTimeout = 10 * time.Second

// Proxy is one sandbox's egress gate on the Mac. It speaks the HTTP proxy
// protocol: CONNECT tunnels for HTTPS, absolute URLs for plain HTTP. Every
// request is checked against Policy and logged, allowed or not. Names are
// resolved on the Mac; the guest has no DNS.
type Proxy struct {
	Policy Checker
	Log    io.Writer // one line per request
	// TunnelPorts are the Mac ports the guest may reach through a tunnel
	// (proto.HeaderTunnel); any other port is refused.
	TunnelPorts map[int]bool
	// CA and Inject, when both set, make the gate read the HTTPS requests to
	// the hosts Inject applies to, and only those, to add their credentials.
	CA     *CA
	Inject Injector
	// UpstreamRoots verifies the real servers of decrypted connections; nil
	// means the Mac's own trusted roots. Tests replace it.
	UpstreamRoots *x509.CertPool
	// Dial reaches a destination; nil means a normal dial. Tests redirect it.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)

	logMu     sync.Mutex
	once      sync.Once
	transport *http.Transport
}

// ServeConn handles one connection from the guest until it closes.
func (p *Proxy) ServeConn(c net.Conn) { p.serve(c, true) }

// ServePlain is ServeConn without credential injection: no connection is
// decrypted, whatever CA and Inject say. For containers in the sandbox, which
// don't trust isolagent's CA; they get end-to-end TLS and no credentials.
func (p *Proxy) ServePlain(c net.Conn) { p.serve(c, false) }

func (p *Proxy) serve(c net.Conn, inject bool) {
	defer c.Close()
	rr := proto.NewRequestReader(c)
	br := rr.R
	for {
		req, err := rr.ReadRequest()
		if err != nil {
			return
		}
		if req.Method == http.MethodConnect {
			p.tunnel(c, br, req, inject)
			return
		}
		if !p.forward(c, req) {
			return
		}
	}
}

// tunnel handles CONNECT: check, dial, answer 200, then copy bytes both ways
// without looking at them (they're TLS). With inject, a credential host's
// connection is intercepted instead (see intercept).
func (p *Proxy) tunnel(c net.Conn, br *bufio.Reader, req *http.Request, inject bool) {
	host, port, err := splitHostPort(req.Host, 443)
	if err != nil {
		p.refuse(c, req, req.Host, http.StatusBadRequest, err.Error())
		return
	}
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	d := p.Policy.Check(host, port, true)
	if !d.Allow {
		p.refuse(c, req, dest, http.StatusForbidden, d.Reason)
		return
	}
	if inject && p.CA != nil && p.Inject != nil && port == 443 && p.Inject.Applies(host) {
		p.intercept(c, br, host, d.Rule)
		return
	}
	up, err := p.dial(req.Context(), dest)
	if err != nil {
		p.log(Entry{Verdict: "ERROR", Method: req.Method, Dest: dest, Rule: d.Rule, Reason: err.Error()})
		writeStatus(c, http.StatusBadGateway, "isolagent: "+err.Error())
		return
	}
	defer up.Close()
	p.log(Entry{Verdict: "ALLOW", Method: req.Method, Dest: dest, Rule: d.Rule})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// br, not c: the client may already have sent the start of its TLS handshake.
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, br); done <- struct{}{} }()
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done // when either side ends, the deferred closes end the other
}

// ServeTunnel connects c to port on the Mac's localhost, if port is one of
// TunnelPorts, and copies bytes both ways. These are host tunnels:
// typically SSM port forwards to databases and caches.
func (p *Proxy) ServeTunnel(c net.Conn, arg string) {
	defer c.Close()
	dest := net.JoinHostPort("localhost", arg)
	port, err := strconv.Atoi(arg)
	if err != nil || !p.TunnelPorts[port] {
		p.log(Entry{Verdict: "DENY", Method: "TUNNEL", Dest: dest, Reason: "not a configured tunnel port (tunnel_ports)"})
		return
	}
	up, err := p.dialNet(context.Background(), "tcp", dest)
	if err != nil {
		p.log(Entry{Verdict: "ERROR", Method: "TUNNEL", Dest: dest, Rule: "tunnel_ports", Reason: err.Error()})
		return
	}
	defer up.Close()
	p.log(Entry{Verdict: "ALLOW", Method: "TUNNEL", Dest: dest, Rule: "tunnel_ports"})
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, c); done <- struct{}{} }()
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done
}

// forward handles one plain-HTTP request with an absolute URL and reports
// whether the connection can carry another one.
func (p *Proxy) forward(c net.Conn, req *http.Request) bool {
	if req.URL.Scheme != "http" || req.URL.Host == "" {
		p.refuse(c, req, req.Host, http.StatusBadRequest, "not a proxy request: use an absolute http:// URL or CONNECT")
		return false
	}
	host, port, err := splitHostPort(req.URL.Host, 80)
	if err != nil {
		p.refuse(c, req, req.URL.Host, http.StatusBadRequest, err.Error())
		return false
	}
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	d := p.Policy.Check(host, port, false)
	if !d.Allow {
		p.refuse(c, req, dest, http.StatusForbidden, d.Reason)
		return false
	}
	out := req.Clone(req.Context())
	out.RequestURI = ""
	for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
		out.Header.Del(h)
	}
	resp, err := p.roundTripper().RoundTrip(out)
	if err != nil {
		p.log(Entry{Verdict: "ERROR", Method: req.Method, Dest: dest, Rule: d.Rule, Reason: err.Error()})
		writeStatus(c, http.StatusBadGateway, "isolagent: "+err.Error())
		return false
	}
	defer resp.Body.Close()
	p.log(Entry{Verdict: "ALLOW", Method: req.Method, Dest: dest, Rule: d.Rule})
	if err := resp.Write(c); err != nil {
		return false
	}
	return !req.Close && !resp.Close
}

func (p *Proxy) roundTripper() *http.Transport {
	p.once.Do(func() {
		p.transport = &http.Transport{
			Proxy:              nil, // never chain to another proxy from the Mac's environment
			DialContext:        p.dialNet,
			DisableCompression: true, // pass bodies through exactly as sent
			IdleConnTimeout:    30 * time.Second,
		}
	})
	return p.transport
}

func (p *Proxy) dial(ctx context.Context, addr string) (net.Conn, error) {
	return p.dialNet(ctx, "tcp", addr)
}

func (p *Proxy) dialNet(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.Dial != nil {
		return p.Dial(ctx, network, addr)
	}
	d := net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, network, addr)
}

// refuse logs a denied request and answers it with status and the reason.
func (p *Proxy) refuse(c net.Conn, req *http.Request, dest string, status int, reason string) {
	p.log(Entry{Verdict: "DENY", Method: req.Method, Dest: dest, Reason: reason})
	writeStatus(c, status, "isolagent egress: "+reason)
}

func writeStatus(w io.Writer, status int, body string) {
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s\n",
		status, http.StatusText(status), len(body)+1, body)
}

// Note logs an event that isn't a request, like a rules reload or a rule
// added with isolagent allow, as a POLICY line.
func (p *Proxy) Note(dest, reason string) {
	p.log(Entry{Verdict: "POLICY", Method: "-", Dest: dest, Reason: reason})
}

func (p *Proxy) log(e Entry) {
	e.Time = time.Now()
	p.logMu.Lock()
	defer p.logMu.Unlock()
	fmt.Fprintln(p.Log, e.Format())
}

// splitHostPort splits host[:port], using def when there's no port.
func splitHostPort(hostport string, def int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		// No port at all is fine; anything else malformed isn't.
		if _, _, err2 := net.SplitHostPort(hostport + ":0"); err2 != nil {
			return "", 0, fmt.Errorf("bad destination %q", hostport)
		}
		return hostport, def, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("bad port in %q", hostport)
	}
	return host, port, nil
}
