package egress

import (
	"bufio"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// ServeGuest accepts the connections the guest opens for its programs (see
// proto.GuestPort) and hands each to the route named by the first word of its
// header line (e.g. proto.HeaderProxy), with the rest of the line as arg
// ("55432" for "tunnel 55432"). Connections of a kind with no route are closed.
//
// It returns once ln is closed (net.ErrClosed). Any other Accept error is one
// connection that failed (on macOS, e.g. too many open files when vz dups the
// connection's socket): it goes to logf, and accepting goes on after a pause
// that doubles up to a second while errors repeat. Returning instead would
// cut the sandbox off from the network for good, with nothing logged.
func ServeGuest(ln net.Listener, routes map[string]func(c net.Conn, arg string), logf func(format string, a ...any)) {
	var pause time.Duration
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			pause = min(max(2*pause, 5*time.Millisecond), time.Second)
			logf("guest connection: accept failed, retrying in %v: %v", pause, err)
			time.Sleep(pause)
			continue
		}
		pause = 0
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
