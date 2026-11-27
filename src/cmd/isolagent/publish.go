package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// publisher makes ports in the guest reachable on the Mac (isolagent ports,
// run -p). Each Mac port listens on 127.0.0.1 only, so nothing else on the
// network reaches the sandbox; each client gets its own vsock connection to
// agentd, which connects it to the guest port.
type publisher struct {
	dial   func() (net.Conn, error) // a new connection to agentd's proto.PublishPort
	tunnel map[int]bool             // the sandbox's tunnel_ports: never published, see publish
	mu     sync.Mutex
	ports  map[int]published // by Mac port
}

type published struct {
	guest int
	ln    net.Listener
}

func newPublisher(dial func() (net.Conn, error), tunnel map[int]bool) *publisher {
	return &publisher{dial: dial, tunnel: tunnel, ports: map[int]published{}}
}

// parsePublish reads a -p value: "8080:3000" (Mac port 8080 to guest port
// 3000), or "3000" for the same port on both sides.
func parsePublish(spec string) (mac, guest int, err error) {
	m, g, found := strings.Cut(spec, ":")
	if !found {
		g = m
	}
	mac, err1 := strconv.Atoi(m)
	guest, err2 := strconv.Atoi(g)
	if err1 != nil || err2 != nil || mac < 1 || mac > 65535 || guest < 1 || guest > 65535 {
		return 0, 0, fmt.Errorf("bad port %q: want <host port>:<guest port> or <port>", spec)
	}
	return mac, guest, nil
}

// portPair is one published port: the Mac's, and the guest's it goes to.
type portPair struct {
	Host  int `json:"host"`
	Guest int `json:"guest"`
}

// maxPortRange caps a -p range, so a typo doesn't open thousands of listeners.
const maxPortRange = 1000

// expandPublish reads a -p value that may name a range: "41000-41009" is ten
// ports, the same on both sides, and "8000-8009:3000-3009" maps one range
// onto another of the same length. Without a dash it's parsePublish.
func expandPublish(spec string) ([]portPair, error) {
	if !strings.Contains(spec, "-") {
		mac, guest, err := parsePublish(spec)
		if err != nil {
			return nil, err
		}
		return []portPair{{mac, guest}}, nil
	}
	bad := fmt.Errorf("bad port range %q: want <first>-<last>, or <first>-<last>:<first>-<last> with as many ports on both sides", spec)
	m, g, found := strings.Cut(spec, ":")
	if !found {
		g = m
	}
	mFirst, mLast, err1 := portRange(m)
	gFirst, gLast, err2 := portRange(g)
	if err1 != nil || err2 != nil || mLast-mFirst != gLast-gFirst {
		return nil, bad
	}
	if mLast-mFirst >= maxPortRange {
		return nil, fmt.Errorf("port range %q: %d ports at most", spec, maxPortRange)
	}
	var out []portPair
	for i := 0; i <= mLast-mFirst; i++ {
		out = append(out, portPair{mFirst + i, gFirst + i})
	}
	return out, nil
}

// portRange reads "<first>-<last>", or one port as a range of one.
func portRange(s string) (first, last int, err error) {
	a, b, found := strings.Cut(s, "-")
	if !found {
		b = a
	}
	first, err1 := strconv.Atoi(a)
	last, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || first < 1 || last > 65535 || first > last {
		return 0, 0, fmt.Errorf("bad port range %q", s)
	}
	return first, last, nil
}

// publish starts forwarding 127.0.0.1:<mac> to the guest port, until stop or
// unpublish; a range is published port by port, and the ones before a failure
// stay. Publishing the same pair again is a no-op. A Mac port in tunnel_ports
// is refused: every sandbox may tunnel to it, so publishing it would hand
// this sandbox's service to the others (tunnel_ports defaults to the same
// list in all of them).
// shortcut: only this sandbox's tunnel_ports are known here, not ports another sandbox's project added.
func (p *publisher) publish(spec string) error {
	pairs, err := expandPublish(spec)
	if err != nil {
		return err
	}
	var errs []error
	for _, pp := range pairs {
		errs = append(errs, p.publishOne(pp.Host, pp.Guest))
	}
	return errors.Join(errs...)
}

func (p *publisher) publishOne(mac, guest int) error {
	if p.tunnel[mac] {
		return fmt.Errorf("host port %d is in tunnel_ports, so other sandboxes can reach it: publish guest port %d on another host port, -p <port>:%d", mac, guest, guest)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.ports[mac]; ok {
		if old.guest == guest {
			return nil
		}
		return fmt.Errorf("host port %d already goes to guest port %d", mac, old.guest)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(mac)))
	if err != nil {
		return err
	}
	p.ports[mac] = published{guest, ln}
	go p.serve(ln, guest)
	return nil
}

func (p *publisher) serve(ln net.Listener, guest int) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go p.relay(c, guest)
	}
}

func (p *publisher) relay(c net.Conn, guest int) {
	defer c.Close()
	up, err := p.dial()
	if err != nil {
		return
	}
	defer up.Close()
	if _, err := fmt.Fprintf(up, "%d\n", guest); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, c); done <- struct{}{} }()
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done
}

// unpublish stops publishing the Mac port, or range of Mac ports, in spec
// (isolagent ports --rm). Connections already open stay until they end. A
// port that isn't published is an error, and the others in a range still go.
func (p *publisher) unpublish(spec string) error {
	first, last, err := portRange(spec)
	if err != nil {
		return fmt.Errorf("bad port %q: want a published host port, or <first>-<last>", spec)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var errs []error
	for mac := first; mac <= last; mac++ {
		pp, ok := p.ports[mac]
		if !ok {
			errs = append(errs, fmt.Errorf("host port %d isn't published", mac))
			continue
		}
		pp.ln.Close()
		delete(p.ports, mac)
	}
	return errors.Join(errs...)
}

// pairs is the published ports, by Mac port.
func (p *publisher) pairs() []portPair {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []portPair{}
	for _, mac := range slices.Sorted(maps.Keys(p.ports)) {
		out = append(out, portPair{mac, p.ports[mac].guest})
	}
	return out
}

// list describes the published ports, one per line, by Mac port.
func (p *publisher) list() []string {
	var out []string
	for _, pp := range p.pairs() {
		out = append(out, fmt.Sprintf("127.0.0.1:%d -> sandbox port %d", pp.Host, pp.Guest))
	}
	return out
}

// stop closes the Mac listeners; connections already open end with the VM.
func (p *publisher) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pp := range p.ports {
		pp.ln.Close()
	}
}
