package main

import (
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
		return 0, 0, fmt.Errorf("bad port %q: want <mac port>:<guest port> or <port>", spec)
	}
	return mac, guest, nil
}

// publish starts forwarding 127.0.0.1:<mac> to the guest port, until stop.
// Publishing the same pair again is a no-op. A Mac port in tunnel_ports is
// refused: every sandbox may tunnel to it, so publishing it would hand this
// sandbox's service to the others (tunnel_ports defaults to the same list in
// all of them).
// shortcut: only this sandbox's tunnel_ports are known here, not ports another sandbox's project added.
func (p *publisher) publish(spec string) error {
	mac, guest, err := parsePublish(spec)
	if err != nil {
		return err
	}
	if p.tunnel[mac] {
		return fmt.Errorf("Mac port %d is in tunnel_ports, so other sandboxes can reach it: publish guest port %d on another Mac port, -p <port>:%d", mac, guest, guest)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.ports[mac]; ok {
		if old.guest == guest {
			return nil
		}
		return fmt.Errorf("Mac port %d already goes to guest port %d", mac, old.guest)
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

// list describes the published ports, one per line, by Mac port.
func (p *publisher) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, mac := range slices.Sorted(maps.Keys(p.ports)) {
		out = append(out, fmt.Sprintf("127.0.0.1:%d -> sandbox port %d", mac, p.ports[mac].guest))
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
