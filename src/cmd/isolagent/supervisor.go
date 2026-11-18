package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// controlRequest is the first line on an instance's control socket. For
// "session", session frames follow, passed through to the VM.
type controlRequest struct {
	Op    string   `json:"op"`              // "session", "down", "allow", "allowed" or "ports"
	Host  string   `json:"host,omitempty"`  // for allow: example.com or .example.com
	Ports []string `json:"ports,omitempty"` // for ports: -p values to publish; none just lists
}

// serveControl answers later commands for a running instance: sessions
// joining it, down, allow, allowed and ports. dial opens a session in the VM; env is added to each
// joining session's Open frame, the same env the first session got.
func serveControl(ln net.Listener, dial func() (net.Conn, error), env []string, down func(), allow func(string) (string, error), allowed func() []string, pub *publisher) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handleControl(c, dial, env, down, allow, allowed, pub)
	}
}

func handleControl(c net.Conn, dial func() (net.Conn, error), env []string, down func(), allow func(string) (string, error), allowed func() []string, pub *publisher) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadSlice('\n')
	var req controlRequest
	if err != nil || json.Unmarshal(line, &req) != nil {
		diag.Printf("control: bad request %q: %v", line, err)
		return
	}
	if req.Op != "session" { // sessions log their own start
		diag.Printf("control: %s %s%s", req.Op, req.Host, strings.Join(req.Ports, " "))
	}
	switch req.Op {
	case "down":
		down()
		io.WriteString(c, "ok\n")
	case "allow":
		rule, err := allow(req.Host)
		if err != nil {
			fmt.Fprintf(c, "error %s\n", err)
			return
		}
		fmt.Fprintf(c, "ok %s\n", rule)
	case "allowed":
		io.WriteString(c, "ok\n")
		for _, r := range allowed() {
			fmt.Fprintln(c, r)
		}
	case "ports":
		var errs []error
		for _, spec := range req.Ports {
			errs = append(errs, pub.publish(spec))
		}
		if err := errors.Join(errs...); err != nil {
			fmt.Fprintf(c, "error %s\n", strings.ReplaceAll(err.Error(), "\n", "; "))
			return
		}
		io.WriteString(c, "ok\n")
		for _, l := range pub.list() {
			fmt.Fprintln(c, l)
		}
	case "session":
		t, payload, err := proto.ReadFrame(br)
		var h proto.SessionHeader
		if err != nil || t != proto.FrameOpen || json.Unmarshal(payload, &h) != nil {
			return
		}
		h.ExtraEnv = append(slices.Clone(env), h.ExtraEnv...)
		vmConn, err := dial()
		if err != nil {
			diag.Printf("joined session %q: open: %v", h.Argv, err)
			proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(-1, "open session: "+err.Error()))
			return
		}
		defer vmConn.Close()
		open, _ := json.Marshal(h)
		if proto.WriteFrame(vmConn, proto.FrameOpen, open) != nil {
			return
		}
		// From here on, frames pass through untouched, in both directions.
		diag.Printf("joined session %q: started", h.Argv)
		go io.Copy(vmConn, br)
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

// requestPorts asks a running instance's supervisor to publish specs (-p
// values) and returns all its published ports.
func requestPorts(sock string, specs []string) ([]string, error) {
	return requestLines(sock, controlRequest{Op: "ports", Ports: specs})
}

// requestLines sends req and reads an "ok" (or "error <why>") line followed
// by one result per line.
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
	reply, err := io.ReadAll(c)
	if err != nil {
		return nil, fmt.Errorf("no reply from the supervisor: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(reply), "\n"), "\n")
	if status, rest, _ := strings.Cut(lines[0], " "); status != "ok" {
		if rest == "" {
			rest = "no reply from the supervisor"
		}
		return nil, errors.New(rest)
	}
	return lines[1:], nil
}
