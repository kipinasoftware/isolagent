package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// controlServer serves a control on a temporary socket. The fake VM reads
// the Open frame it's given, echoes Stdin back as Stdout, and exits with 7 on
// end of input.
func controlServer(t *testing.T, dialErr error) (sock string, opened chan proto.SessionHeader, downs *atomic.Int32) {
	t.Helper()
	sock = filepath.Join(t.TempDir(), "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	opened = make(chan proto.SessionHeader, 1)
	downs = &atomic.Int32{}
	dial := func() (net.Conn, error) {
		if dialErr != nil {
			return nil, dialErr
		}
		host, vmSide := net.Pipe()
		go func() {
			defer vmSide.Close()
			_, p, err := proto.ReadFrame(vmSide)
			if err != nil {
				return
			}
			var h proto.SessionHeader
			json.Unmarshal(p, &h)
			opened <- h
			for {
				typ, p, err := proto.ReadFrame(vmSide)
				if err != nil {
					return
				}
				if typ == proto.FrameStdin && len(p) == 0 {
					proto.WriteFrame(vmSide, proto.FrameExit, proto.EncodeExit(7, ""))
					return
				}
				proto.WriteFrame(vmSide, proto.FrameStdout, p)
			}
		}()
		return host, nil
	}
	allow := func(h string) (string, error) {
		if strings.Contains(h, "*") {
			return "", errors.New("not a domain name")
		}
		return strings.ToLower(h), nil
	}
	ct := &control{dial: dial, env: []string{"HTTPS_PROXY=http://127.0.0.1:3128", "GIT_AUTHOR_NAME=Erkka"},
		features: []string{proto.FeatureStderr}, down: func() { downs.Add(1) }, allow: allow, allowed: func() []string { return []string{"example.com", ".npmjs.org"} }, pub: newPublisher(fakeGuest, nil), query: fakeQuery}
	go ct.serve(ln)
	return sock, opened, downs
}

func TestControlSession(t *testing.T) {
	sock, opened, _ := controlServer(t, nil)
	c, err := joinDial(sock)()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	h, _ := json.Marshal(proto.SessionHeader{Argv: []string{"zsh"}, ExtraEnv: []string{"FROM_CLIENT=1"}, TTY: true})
	proto.WriteFrame(c, proto.FrameOpen, h)

	got := <-opened
	if !slices.Equal(got.Argv, []string{"zsh"}) || !got.TTY {
		t.Errorf("VM got header %+v", got)
	}
	// The supervisor's env comes first, the client's own after it.
	if want := []string{"HTTPS_PROXY=http://127.0.0.1:3128", "GIT_AUTHOR_NAME=Erkka", "FROM_CLIENT=1"}; !slices.Equal(got.ExtraEnv, want) {
		t.Errorf("extra env %q, want %q", got.ExtraEnv, want)
	}

	proto.WriteFrame(c, proto.FrameStdin, []byte("hello"))
	if typ, p, err := proto.ReadFrame(c); err != nil || typ != proto.FrameStdout || string(p) != "hello" {
		t.Errorf("echo: %d %q %v", typ, p, err)
	}
	proto.WriteFrame(c, proto.FrameStdin, nil)
	typ, p, err := proto.ReadFrame(c)
	if code, _, _ := proto.DecodeExit(p); err != nil || typ != proto.FrameExit || code != 7 {
		t.Errorf("exit: %d %v code %d", typ, err, code)
	}
}

func TestControlDown(t *testing.T) {
	sock, _, downs := controlServer(t, nil)
	if err := requestDown(sock); err != nil {
		t.Fatal(err)
	}
	if downs.Load() != 1 {
		t.Errorf("down called %d times", downs.Load())
	}
	if err := requestDown(filepath.Join(t.TempDir(), "nobody.sock")); err == nil {
		t.Error("down to a missing socket succeeded")
	}
}

func TestControlSessionVMRefuses(t *testing.T) {
	sock, _, _ := controlServer(t, errors.New("vsock: connection refused"))
	c, err := joinDial(sock)()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	h, _ := json.Marshal(proto.SessionHeader{Argv: []string{"zsh"}})
	proto.WriteFrame(c, proto.FrameOpen, h)
	typ, p, err := proto.ReadFrame(c)
	code, msg, _ := proto.DecodeExit(p)
	if err != nil || typ != proto.FrameExit || code != -1 || !strings.Contains(msg, "connection refused") {
		t.Errorf("got %d %v (%d, %q)", typ, err, code, msg)
	}
}

func TestJoinArgv(t *testing.T) {
	if got := joinArgv([]string{"claude", "--continue"}); !slices.Equal(got, []string{"claude", "--continue"}) {
		t.Errorf("run joins with %q", got)
	}
	if got := joinArgv(nil); !slices.Equal(got, []string{"zsh"}) {
		t.Errorf("a shell joins with %q", got)
	}
}

func TestControlAllow(t *testing.T) {
	sock, _, _ := controlServer(t, nil)
	if rule, err := requestAllow(sock, "Example.com"); err != nil || rule != "example.com" {
		t.Errorf("got %q, %v", rule, err)
	}
	if _, err := requestAllow(sock, "*.example.com"); err == nil || !strings.Contains(err.Error(), "not a domain name") {
		t.Errorf("bad rule: %v", err)
	}
}

func TestControlAllowed(t *testing.T) {
	sock, _, _ := controlServer(t, nil)
	if got, err := requestAllowed(sock); err != nil || !slices.Equal(got, []string{"example.com", ".npmjs.org"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestAllowArgsSave(t *testing.T) {
	if tgt, host, err := allowArgs(nil, true); err != nil || len(tgt) != 0 || host != "" {
		t.Errorf("no args: %q %q %v", tgt, host, err)
	}
	if tgt, host, err := allowArgs([]string{"repo"}, true); err != nil || tgt[0] != "repo" || host != "" {
		t.Errorf("one arg: %q %q %v", tgt, host, err)
	}
	if tgt, host, err := allowArgs([]string{"repo", "a.com"}, true); err != nil || tgt[0] != "repo" || host != "a.com" {
		t.Errorf("two args: %q %q %v", tgt, host, err)
	}
}

func TestAllowArgs(t *testing.T) {
	if tgt, host, err := allowArgs([]string{"example.com"}, false); err != nil || len(tgt) != 0 || host != "example.com" {
		t.Errorf("one arg: %q %q %v", tgt, host, err)
	}
	if tgt, host, err := allowArgs([]string{"claude-sandbox-repo", ".example.com"}, false); err != nil || tgt[0] != "claude-sandbox-repo" || host != ".example.com" {
		t.Errorf("two args: %q %q %v", tgt, host, err)
	}
	for _, bad := range [][]string{nil, {"a", "b", "c"}} {
		if _, _, err := allowArgs(bad, false); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestControlPorts(t *testing.T) {
	sock, _, _ := controlServer(t, nil)
	if list, err := requestPorts(sock, nil); err != nil || len(list) != 0 {
		t.Errorf("nothing published: %q, %v", list, err)
	}
	mac := freePort(t)
	list, err := requestPorts(sock, []string{strconv.Itoa(mac) + ":3000"})
	if want := []string{"127.0.0.1:" + strconv.Itoa(mac) + " -> sandbox port 3000"}; err != nil || !slices.Equal(list, want) {
		t.Errorf("got %q, %v; want %q", list, err, want)
	}
	if _, err := requestPorts(sock, []string{strconv.Itoa(mac) + ":4000"}); err == nil || !strings.Contains(err.Error(), "already goes to guest port 3000") {
		t.Errorf("conflicting port: %v", err)
	}
}

// A counted reply needs no EOF: the connection here never closes, as now and
// then on Windows the client never learns it has.
func TestReadLinesCounted(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go writeLines(server, []string{"example.com", ".npmjs.org"})
	client.SetDeadline(time.Now().Add(5 * time.Second))
	got, err := readLines(bufio.NewReader(client))
	if err != nil || !slices.Equal(got, []string{"example.com", ".npmjs.org"}) {
		t.Errorf("got %q, %v", got, err)
	}
}

// A supervisor from before the count: results until the close.
func TestReadLinesOldSupervisor(t *testing.T) {
	for reply, want := range map[string][]string{
		"ok\na\nb\n":      {"a", "b"},
		"ok\n":            nil,
		"error no such\n": nil,
		"ok 3\na\n":       nil,
	} {
		got, err := readLines(bufio.NewReader(strings.NewReader(reply)))
		if wantErr := strings.HasPrefix(reply, "error") || strings.HasPrefix(reply, "ok 3"); (err != nil) != wantErr || !slices.Equal(got, want) {
			t.Errorf("%q: got %q, %v", reply, got, err)
		}
	}
}
