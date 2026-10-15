package egress

import (
	"bufio"
	"io"
	"net"
	"strings"
)

// ServeGuest accepts the connections the guest opens for its programs (see
// proto.GuestPort) and hands each to the route named by the first word of its
// header line (e.g. proto.HeaderProxy), with the rest of the line as arg
// ("55432" for "tunnel 55432"). Connections of a kind with no route are closed.
func ServeGuest(ln net.Listener, routes map[string]func(c net.Conn, arg string)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			br := bufio.NewReader(c)
			line, err := br.ReadSlice('\n') // fails on a header longer than the buffer
			kind, arg, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
			serve := routes[kind]
			if err != nil || serve == nil {
				c.Close()
				return
			}
			serve(bufferedConn{c, br}, arg) // br may already hold the start of the request
		}()
	}
}

// bufferedConn reads through r, which has buffered some of the connection.
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }
