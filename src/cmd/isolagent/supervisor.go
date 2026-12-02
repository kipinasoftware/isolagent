package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// controlRequest is the first line on an instance's control socket. For
// "session", session frames follow, passed through to the VM.
type controlRequest struct {
	Op     string   `json:"op"`               // "session", "down", "allow", "allowed", "ports", "status", "stats" or "procs"
	Host   string   `json:"host,omitempty"`   // for allow: example.com or .example.com
	Ports  []string `json:"ports,omitempty"`  // for ports: -p values to publish; none just lists
	Remove []string `json:"remove,omitempty"` // for ports: host ports (or ranges) to stop publishing
}

// controlStatus is the reply to "status": one line of JSON.
type controlStatus struct {
	Sessions int        `json:"sessions"` // open now, the first one of isolagent run included
	Ports    []portPair `json:"ports"`
	// Stopping: down was asked, or the idle timeout passed; the VM is on its
	// way out, and a new session would be cut short.
	Stopping bool `json:"stopping,omitempty"`
}

// control answers later commands for a running instance on its control
// socket: sessions joining it, down, allow, allowed, ports, status, and
// stats and procs for top.
type control struct {
	dial func() (net.Conn, error) // opens a session in the VM
	env  []string                 // added to each joining session's Open frame, the same env the first session got
	cwd  string                   // where a session that names no directory starts; empty: the image's WORKDIR
	// features is what the VM's agentd can do (proto.Hello), so a session
	// asking for more is refused here instead of being run wrong.
	features []string
	down     func()
	allow    func(string) (string, error)
	allowed  func() []string // the rules allow added, in order
	pub      *publisher
	query    func(op string) ([]byte, error) // top's stats and procs, from the guest
	// idle stops the sandbox (down) after this long with no open sessions;
	// zero never does. The count starts with watchIdle.
	idle time.Duration

	mu       sync.Mutex
	sessions int
	timer    *time.Timer
	stopping bool
}

// serve answers requests on ln until it's closed.
func (ct *control) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go ct.handle(c)
	}
}

// stop is down, once: it also marks the instance as stopping.
func (ct *control) stop() {
	ct.mu.Lock()
	first := !ct.stopping
	ct.stopping = true
	ct.mu.Unlock()
	if first {
		ct.down()
	}
}

// watchIdle starts the idle timeout, from now when no session is open.
func (ct *control) watchIdle() {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	ct.armIdle()
}

// armIdle starts the idle timer when it should run. The caller holds mu.
func (ct *control) armIdle() {
	if ct.idle <= 0 || ct.sessions > 0 || ct.stopping {
		return
	}
	if ct.timer != nil {
		ct.timer.Stop()
	}
	ct.timer = time.AfterFunc(ct.idle, func() {
		ct.mu.Lock()
		idle := ct.sessions == 0
		ct.mu.Unlock()
		if idle { // a session that opened as the timer fired keeps the sandbox
			diag.Printf("no open sessions for %v: stopping", ct.idle)
			ct.stop()
		}
	})
}

// sessionOpened counts a session in; its return value counts it out again,
// which starts the idle timeout when it was the last.
func (ct *control) sessionOpened() (closed func()) {
	ct.mu.Lock()
	ct.sessions++
	if ct.timer != nil {
		ct.timer.Stop()
	}
	ct.mu.Unlock()
	return func() {
		ct.mu.Lock()
		ct.sessions--
		ct.armIdle()
		ct.mu.Unlock()
	}
}

func (ct *control) status() controlStatus {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	return controlStatus{Sessions: ct.sessions, Ports: ct.pub.pairs(), Stopping: ct.stopping}
}

// oldAgentd is what a session gets that needs a newer agentd than the image has.
const oldAgentd = "the sandbox's image has an agentd from before isolagent could keep stderr apart from stdout: rebuild the image (isolagent build <flavor>) and start the sandbox again"

// checkSession says why a joining session can't run as asked, or nil. Env
// the supervisor sets for every session (the proxy, CA paths, credential
// placeholders, DOCKER_HOST) isn't the caller's to replace: a session
// without it would lose its way out, or its credentials.
func (ct *control) checkSession(h proto.SessionHeader) error {
	for _, kv := range h.ExtraEnv {
		k, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(ct.env, func(e string) bool { return strings.HasPrefix(e, k+"=") }) {
			return fmt.Errorf("env %s: isolagent sets it for every session in this sandbox, so it can't be changed", k)
		}
	}
	if h.SeparateStderr && !slices.Contains(ct.features, proto.FeatureStderr) {
		return errors.New(oldAgentd)
	}
	return nil
}

func (ct *control) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadSlice('\n')
	var req controlRequest
	if err != nil || json.Unmarshal(line, &req) != nil {
		diag.Printf("control: bad request %q: %v", line, err)
		return
	}
	if req.Op != "session" && req.Op != "status" && req.Op != "stats" && req.Op != "procs" { // sessions log their own start; status and top ask often
		diag.Printf("control: %s %s%s", req.Op, req.Host, strings.Join(append(slices.Clone(req.Ports), req.Remove...), " "))
	}
	switch req.Op {
	case "down":
		ct.stop()
		io.WriteString(c, "ok\n")
	case "status":
		reply, _ := json.Marshal(ct.status())
		c.Write(append(reply, '\n'))
	case "allow":
		rule, err := ct.allow(req.Host)
		if err != nil {
			fmt.Fprintf(c, "error %s\n", err)
			return
		}
		fmt.Fprintf(c, "ok %s\n", rule)
	case "allowed":
		writeLines(c, ct.allowed())
	case "ports":
		var errs []error
		for _, spec := range req.Remove {
			errs = append(errs, ct.pub.unpublish(spec))
		}
		for _, spec := range req.Ports {
			errs = append(errs, ct.pub.publish(spec))
		}
		if err := errors.Join(errs...); err != nil {
			fmt.Fprintf(c, "error %s\n", strings.ReplaceAll(err.Error(), "\n", "; "))
			return
		}
		writeLines(c, ct.pub.list())
	case "stats", "procs":
		out, err := ct.query(req.Op)
		if err != nil {
			fmt.Fprintf(c, "error %s\n", strings.ReplaceAll(err.Error(), "\n", "; "))
			return
		}
		fmt.Fprintf(c, "ok %s\n", out)
	case "session":
		t, payload, err := proto.ReadFrame(br)
		var h proto.SessionHeader
		if err != nil || t != proto.FrameOpen || json.Unmarshal(payload, &h) != nil {
			return
		}
		if err := ct.checkSession(h); err != nil {
			diag.Printf("joined session %q: refused: %v", h.Argv, err)
			proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(-1, err.Error()))
			closeAfterReply(c)
			return
		}
		h.ExtraEnv = append(slices.Clone(ct.env), h.ExtraEnv...)
		if h.Cwd == "" {
			h.Cwd = ct.cwd
		}
		defer ct.sessionOpened()()
		vmConn, err := ct.dial()
		if err != nil {
			diag.Printf("joined session %q: open: %v", h.Argv, err)
			proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(-1, "open session: "+err.Error()))
			closeAfterReply(c)
			return
		}
		defer vmConn.Close()
		open, _ := json.Marshal(h)
		if proto.WriteFrame(vmConn, proto.FrameOpen, open) != nil {
			return
		}
		// From here on, frames pass through untouched, in both directions.
		// When the client goes away, so does the VM's side: that's what makes
		// agentd hang the process up, even one that never prints anything.
		diag.Printf("joined session %q: started", h.Argv)
		go func() {
			io.Copy(vmConn, br)
			vmConn.Close()
		}()
		_, err = io.Copy(c, vmConn)
		diag.Printf("joined session %q: ended, %v", h.Argv, err)
	}
}

// joinDial connects to a running instance's supervisor for a new session.
func joinDial(sock string) func() (net.Conn, error) {
	return func() (net.Conn, error) {
		c, err := net.Dial("unix", sock)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(c, `{"op":"session"}`+"\n"); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}
}

// requestDown asks a running instance's supervisor to stop it.
func requestDown(sock string) error {
	c, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, `{"op":"down"}`+"\n"); err != nil {
		return err
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || strings.TrimSpace(reply) != "ok" {
		return errors.Join(fmt.Errorf("the supervisor didn't confirm"), err)
	}
	return nil
}

// requestAllow asks a running instance's supervisor to let it reach host
// until it stops, and returns the rule as the gate stored it.
func requestAllow(sock, host string) (string, error) {
	c, err := net.Dial("unix", sock)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	req, _ := json.Marshal(controlRequest{Op: "allow", Host: host})
	if _, err := c.Write(append(req, '\n')); err != nil {
		return "", err
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("no reply from the supervisor: %w", err)
	}
	status, rest, _ := strings.Cut(strings.TrimSpace(reply), " ")
	if status != "ok" {
		return "", errors.New(rest)
	}
	return rest, nil
}

// requestAllowed asks a running instance's supervisor for the rules
// isolagent allow added to it.
func requestAllowed(sock string) ([]string, error) {
	return requestLines(sock, controlRequest{Op: "allowed"})
}

// requestStatus asks a running instance's supervisor what it has open. It
// answers only once sessions can be opened. errOldSupervisor: it's ready too,
// but was started by an isolagent from before status existed.
func requestStatus(sock string, timeout time.Duration) (controlStatus, error) {
	var st controlStatus
	c, err := net.Dial("unix", sock)
	if err != nil {
		return st, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(c, `{"op":"status"}`+"\n"); err != nil {
		return st, err
	}
	reply, err := bufio.NewReader(c).ReadBytes('\n')
	if errors.Is(err, io.EOF) && len(reply) == 0 {
		return st, errOldSupervisor
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(reply, &st)
}

var errOldSupervisor = errors.New("the sandbox's supervisor is from an older isolagent, which doesn't report its status")

// requestPorts asks a running instance's supervisor to publish specs (-p
// values) and to stop publishing remove (host ports or ranges), and returns
// all its published ports.
func requestPorts(sock string, specs []string, remove ...string) ([]string, error) {
	lines, err := requestLines(sock, controlRequest{Op: "ports", Ports: specs, Remove: remove})
	if err != nil {
		return nil, err
	}
	// A supervisor from before --rm ignores it and answers with the list as it was.
	for _, spec := range remove {
		if first, last, err := portRange(spec); err == nil {
			for _, l := range lines {
				var mac, guest int
				if n, _ := fmt.Sscanf(l, "127.0.0.1:%d -> sandbox port %d", &mac, &guest); n == 2 && mac >= first && mac <= last {
					return nil, fmt.Errorf("port %d is still published: %w", mac, errOldSupervisor)
				}
			}
		}
	}
	return lines, nil
}

// writeLines answers a request with results: "ok <n>", then the n results,
// one per line. The count lets the client stop without waiting for the
// close, whose EOF a Windows AF_UNIX client now and then never sees.
// (Clients from before the count look only at the "ok".)
func writeLines(c net.Conn, lines []string) {
	var b strings.Builder
	fmt.Fprintf(&b, "ok %d\n", len(lines))
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	io.WriteString(c, b.String())
}

// requestLines sends req and reads the reply writeLines makes, or an
// "error <why>" line.
func requestLines(sock string, req controlRequest) ([]string, error) {
	c, err := net.Dial("unix", sock)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	line, _ := json.Marshal(req)
	if _, err := c.Write(append(line, '\n')); err != nil {
		return nil, err
	}
	return readLines(bufio.NewReader(c))
}

// readLines reads a writeLines reply. A supervisor from before the count
// answers a bare "ok" and ends its results by closing.
func readLines(r *bufio.Reader) ([]string, error) {
	first, err := r.ReadString('\n')
	if err != nil && first == "" {
		return nil, fmt.Errorf("no reply from the supervisor: %w", err)
	}
	status, rest, _ := strings.Cut(strings.TrimSuffix(first, "\n"), " ")
	if status != "ok" {
		if rest == "" {
			rest = "no reply from the supervisor"
		}
		return nil, errors.New(rest)
	}
	if n, err := strconv.Atoi(rest); err == nil {
		lines := make([]string, 0, n)
		for range n {
			l, err := r.ReadString('\n')
			if err != nil {
				return nil, fmt.Errorf("the supervisor's reply ended early: %w", err)
			}
			lines = append(lines, strings.TrimSuffix(l, "\n"))
		}
		return lines, nil
	}
	more, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("no reply from the supervisor: %w", err)
	}
	if len(more) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(more), "\n"), "\n"), nil
}

// guestQueries answers top's stats and procs from the guest (call is
// m.Call), each through its own guestCache.
func guestQueries(call func(op string, argv ...string) (proto.Response, error)) func(op string) ([]byte, error) {
	stats := &guestCache[proto.Stats]{call: func() (proto.Response, error) { return call("stats") }}
	procs := &guestCache[proto.Procs]{call: func() (proto.Response, error) { return call("procs") }}
	return func(op string) ([]byte, error) {
		if op == "procs" {
			return procs.get()
		}
		return stats.get()
	}
}

// guestCache asks the guest at most once a second, and never queues: while
// a call is waiting on the guest, others get the last answer at once. Agent
// calls have no timeout, so a guest that never answers would otherwise pile
// up a blocked handler, and its socket, for every top refresh.
type guestCache[T any] struct {
	call   func() (proto.Response, error)
	flight sync.Mutex // held during the guest call
	mu     sync.Mutex // guards the answer
	at     time.Time
	out    []byte
	err    error
}

// maxGuestAnswer caps what a guest may send for stats or procs. A real procs
// answer (maxProcs processes, maxCmd-byte command lines) is under 1 MB.
const maxGuestAnswer = 1 << 20

var errGuestBusy = errors.New("the guest hasn't answered yet")

// get is T as one line of JSON. Decoding into T and encoding again is the
// check: the guest is untrusted, and only T's typed fields reach the client,
// with no raw newlines.
func (c *guestCache[T]) get() ([]byte, error) {
	c.mu.Lock()
	fresh := !c.at.IsZero() && time.Since(c.at) < time.Second
	out, err := c.out, c.err
	c.mu.Unlock()
	if fresh {
		return out, err
	}
	if !c.flight.TryLock() {
		if out == nil && err == nil {
			err = errGuestBusy
		}
		return out, err
	}
	defer c.flight.Unlock()
	resp, err := c.call()
	var v T
	out = nil
	if err == nil && len(resp.Output) > maxGuestAnswer {
		err = fmt.Errorf("guest answer of %d bytes is over the %d limit", len(resp.Output), maxGuestAnswer)
	}
	if err == nil {
		err = json.Unmarshal([]byte(resp.Output), &v)
	}
	if err == nil {
		out, err = json.Marshal(v)
	}
	c.mu.Lock()
	c.out, c.err, c.at = out, err, time.Now()
	c.mu.Unlock()
	return out, err
}

// requestGuest asks a running instance's supervisor for op ("stats" or
// "procs") and decodes the answer into v. It gives up after timeout, so a
// busy guest can't stall top.
func requestGuest(sock, op string, timeout time.Duration, v any) error {
	c, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	req, _ := json.Marshal(controlRequest{Op: op})
	if _, err := c.Write(append(req, '\n')); err != nil {
		return err
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return fmt.Errorf("no reply from the supervisor: %w", err)
	}
	status, rest, _ := strings.Cut(strings.TrimSpace(reply), " ")
	if status != "ok" {
		return errors.New(rest)
	}
	return json.Unmarshal([]byte(rest), v)
}

// closeAfterReply ends a session refused before it started, once the client
// has its exit frame. The client may still be sending stdin, and on Windows
// closing a socket with unread input resets it, discarding the reply the
// client hasn't read yet. So: half-close, then drain until the client hangs
// up (or a second passes).
func closeAfterReply(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	io.Copy(io.Discard, c)
}
