package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/openurl"
	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

// gateway is what a sandbox's programs reach on the host: the egress gate
// and its live rules.
type gateway struct {
	live  *egress.LivePolicy
	proxy *egress.Proxy
	stop  func()

	mu    sync.Mutex
	added []string // rules from isolagent allow, which isolagent allow --save writes to the project file
}

// allow adds a rule to this sandbox's gate only, until it stops (isolagent allow).
func (g *gateway) allow(rule string) (string, error) {
	r, err := g.live.Allow(rule)
	if err == nil {
		g.proxy.Note(r, "added by isolagent allow until this sandbox stops")
		g.mu.Lock()
		g.added = append(g.added, r)
		g.mu.Unlock()
	}
	return r, err
}

// allowed is what allow added, in order.
func (g *gateway) allowed() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.added)
}

// startGateway opens the egress gate (kitRules, then the allow list of the
// flavor's settings file, re-read when it changes; the sandbox's log), tunnels to tunnelPorts on the Mac, and, when md
// isn't nil, the credential endpoint.
func startGateway(m *vm.Machine, p *instance.Plan, configDir string, md *creds.Metadata, tunnelPorts []int, kitRules []string, openURLs []string) (*gateway, error) {
	rules := p.Flavor.Settings
	if _, err := os.Stat(rules); errors.Is(err, fs.ErrNotExist) {
		log.Printf("flavor %s has no %s: all outbound traffic is denied until it has allow rules", p.Flavor.Name, config.FlavorFile)
	}
	logPath := instance.EgressLog(configDir, p.Name)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	g := &gateway{proxy: &egress.Proxy{Log: f, TunnelPorts: map[int]bool{}}}
	if g.live, err = egress.NewLivePolicy(rules, kitRules, config.AllowRules, func(msg string) { g.proxy.Note(rules, msg) }); err != nil {
		f.Close()
		return nil, err
	}
	g.proxy.Policy = g.live
	for _, port := range tunnelPorts {
		g.proxy.TunnelPorts[port] = true
	}
	ln, err := m.Listen(proto.GuestPort)
	if err != nil {
		f.Close()
		return nil, err
	}
	routes := map[string]func(net.Conn, string){
		proto.HeaderProxy:      func(c net.Conn, _ string) { g.proxy.ServeConn(c) },
		proto.HeaderProxyPlain: func(c net.Conn, _ string) { g.proxy.ServePlain(c) },
		proto.HeaderTunnel:     g.proxy.ServeTunnel,
	}
	hosts, err := egress.NewPolicy(openURLs, rules)
	if err != nil {
		ln.Close()
		f.Close()
		return nil, fmt.Errorf("open_urls: %w", err)
	}
	opener := &openurl.Opener{Policy: g.live, Hosts: hosts, Open: openurl.HostOpen, Note: func(link, verdict, reason string) {
		if reason != "" {
			verdict += ": " + reason
		}
		g.proxy.Note(link, "open-url "+verdict)
	}}
	routes[proto.HeaderOpenURL] = opener.ServeConn
	if md != nil {
		routes[proto.HeaderCreds] = func(c net.Conn, _ string) { md.ServeConn(c) }
	}
	go egress.ServeGuest(ln, routes, func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		diag.Print(msg)        // the supervisor log
		g.proxy.Note("-", msg) // and the egress log, where a sandbox without network gets looked into
	})
	g.stop = func() { ln.Close(); f.Close() }
	return g, nil
}
