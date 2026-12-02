//go:build !windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
)

// serveForward accepts TCP connections from programs in the guest on ln and
// relays each one to the host over a new connection from dial, which starts
// with the header line naming what it is (e.g. proto.HeaderProxy).
func serveForward(ln net.Listener, header string, dial func() (net.Conn, error)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("forward %s: %v", header, err)
			return
		}
		go relay(c, header, dial)
	}
}

func relay(c net.Conn, header string, dial func() (net.Conn, error)) {
	defer c.Close()
	up, err := dial()
	if err != nil {
		log.Printf("forward %s: %v", header, err)
		return
	}
	defer up.Close()
	if _, err := io.WriteString(up, header+"\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, c); done <- struct{}{} }()
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done // when either side ends, the deferred closes end the other
}

// tunnels are the tunnel listeners already open, by port.
var tunnels = struct {
	sync.Mutex
	open map[int]bool
}{open: map[int]bool{}}

// openTunnels listens on 127.0.0.1:<port> for each port not open yet, and
// forwards each connection to the host with the header "tunnel <port>",
// where the host connects it to the same port on the Mac's localhost.
func openTunnels(ports []string, dial func() (net.Conn, error)) error {
	tunnels.Lock()
	defer tunnels.Unlock()
	var errs []error
	for _, p := range ports {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("bad tunnel port %q", p))
			continue
		}
		if tunnels.open[port] {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", p))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		tunnels.open[port] = true
		go serveForward(ln, "tunnel "+p, dial)
	}
	return errors.Join(errs...)
}

// servePublished connects one connection from the host's published port to
// the guest port named on its first line, on the guest's own 127.0.0.1.
func servePublished(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	port, perr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || perr != nil || port < 1 || port > 65535 {
		log.Printf("publish: bad header %q", line)
		return
	}
	up, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return // nothing listens there (yet): the Mac client sees the connection close
	}
	defer up.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, br); done <- struct{}{} }() // br may already hold the client's first bytes
	go func() { io.Copy(c, up); done <- struct{}{} }()
	<-done
}
