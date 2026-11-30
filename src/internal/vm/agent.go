// Package vm boots microVMs and talks to the guest agent (agentd) in them.
package vm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// agent is the host side of the control connection: agentd dials the host on
// proto.HostPort once it's ready, sends Hello, then answers Requests in order.
// Calls are serialized: each waits for the one before to get its response.
type agent struct {
	mu    sync.Mutex
	conn  net.Conn
	enc   *json.Encoder
	sc    *bufio.Scanner
	id    int
	hello proto.Hello
}

// acceptAgent waits up to timeout for agentd to connect on ln and send Hello.
// The caller closes ln.
func acceptAgent(ln net.Listener, timeout time.Duration) (*agent, error) {
	deadline := time.Now().Add(timeout)
	type accepted struct {
		c   net.Conn
		err error
	}
	ch := make(chan accepted, 1) // buffered: Accept may finish after we've given up
	go func() { c, err := ln.Accept(); ch <- accepted{c, err} }()

	var conn net.Conn
	select {
	case a := <-ch:
		if a.err != nil {
			return nil, a.err
		}
		conn = a.c
	case <-time.After(timeout):
		return nil, fmt.Errorf("guest agent did not connect within %v", timeout)
	}

	a := &agent{conn: conn, enc: json.NewEncoder(conn), sc: bufio.NewScanner(conn)}
	a.sc.Buffer(make([]byte, 64*1024), 16*1024*1024) // exec output can be large
	// The deadline also covers Hello: an agent that connects but stays silent must not hang us.
	_ = conn.SetReadDeadline(deadline)
	if err := a.read(&a.hello); err != nil {
		conn.Close()
		return nil, fmt.Errorf("hello: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	return a, nil
}

// Call sends one request and waits for its response. An error reported by
// agentd is returned as a Go error, along with the response.
func (a *agent) Call(op string, argv ...string) (proto.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.id++
	if err := a.enc.Encode(proto.Request{ID: a.id, Op: op, Argv: argv}); err != nil {
		return proto.Response{}, err
	}
	var resp proto.Response
	if err := a.read(&resp); err != nil {
		return resp, err
	}
	if resp.ID != a.id {
		return resp, fmt.Errorf("response id %d, want %d", resp.ID, a.id)
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// callWithin is Call given up after d: the connection is closed, which also
// ends a read another Call is stuck in, so a guest that never answers can't
// hold the caller (or a Call waiting for the lock) forever.
func (a *agent) callWithin(d time.Duration, op string) error {
	done := make(chan error, 1)
	go func() {
		_, err := a.Call(op)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		a.conn.Close()
		return fmt.Errorf("no answer within %v", d)
	}
}

func (a *agent) read(v any) error {
	if !a.sc.Scan() {
		return errors.Join(errors.New("connection closed"), a.sc.Err())
	}
	return json.Unmarshal(a.sc.Bytes(), v)
}
