//go:build !windows

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mdlayher/vsock"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// testSession plays the host side of one session over an in-memory connection.
type testSession struct {
	t      *testing.T
	conn   net.Conn
	frames chan frame      // every frame agentd sends, in order
	done   chan struct{}   // closed when serveSession returns
	out    strings.Builder // all Stdout seen so far
	errOut strings.Builder // all Stderr seen so far (sessions with SeparateStderr)
	acked  bool            // the empty Stderr frame that answers such a session's Open came first
	seen   int             // frames read by waitExit
}

type frame struct {
	typ     proto.FrameType
	payload []byte
}

// startSession starts serveSession and sends it header as the Open frame.
// The process runs in a temp dir, since the default /root doesn't exist on a Mac.
func startSession(t *testing.T, h proto.SessionHeader) *testSession {
	t.Helper()
	if h.Cwd == "" {
		h.Cwd = t.TempDir()
	}
	if h.Rows == 0 {
		h.Rows, h.Cols = 24, 80
	}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return startRaw(t, proto.FrameOpen, b)
}

// startRaw starts serveSession with an arbitrary first frame.
func startRaw(t *testing.T, typ proto.FrameType, payload []byte) *testSession {
	t.Helper()
	host, guest := net.Pipe()
	s := &testSession{t: t, conn: host, frames: make(chan frame, 64), done: make(chan struct{})}
	go func() { serveSession(guest); close(s.done) }()
	go func() {
		defer close(s.frames)
		for {
			typ, p, err := proto.ReadFrame(host)
			if err != nil {
				return
			}
			s.frames <- frame{typ, p}
		}
	}()
	t.Cleanup(func() { host.Close() })
	s.send(typ, payload)
	return s
}

func (s *testSession) send(typ proto.FrameType, payload []byte) {
	s.t.Helper()
	if err := proto.WriteFrame(s.conn, typ, payload); err != nil {
		s.t.Fatalf("send frame type %d: %v", typ, err)
	}
}

// waitFor reads output until it contains want.
func (s *testSession) waitFor(want string) {
	s.t.Helper()
	timeout := time.After(5 * time.Second)
	for !strings.Contains(s.out.String(), want) {
		select {
		case f, ok := <-s.frames:
			if !ok || f.typ != proto.FrameStdout {
				s.t.Fatalf("waiting for %q: session ended; output so far %q", want, s.out.String())
			}
			s.out.Write(f.payload)
		case <-timeout:
			s.t.Fatalf("timed out waiting for %q; output so far %q", want, s.out.String())
		}
	}
}

// waitExit reads output until the Exit frame and returns its contents.
func (s *testSession) waitExit() (code int, msg string) {
	s.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				s.t.Fatalf("connection closed without an exit frame; output %q", s.out.String())
			}
			s.seen++
			if f.typ == proto.FrameStdout {
				s.out.Write(f.payload)
				continue
			}
			if f.typ == proto.FrameStderr {
				s.acked = s.acked || s.seen == 1 && len(f.payload) == 0
				s.errOut.Write(f.payload)
				continue
			}
			if f.typ != proto.FrameExit {
				s.t.Fatalf("unexpected frame type %d", f.typ)
			}
			code, msg, err := proto.DecodeExit(f.payload)
			if err != nil {
				s.t.Fatal(err)
			}
			return code, msg
		case <-timeout:
			s.t.Fatalf("timed out waiting for exit; output so far %q", s.out.String())
		}
	}
}

func TestSessionOutputAndExitCode(t *testing.T) {
	tests := []struct {
		script   string
		wantOut  string
		wantCode int
	}{
		{"echo hello", "hello", 0},
		{"echo before; exit 3", "before", 3},
		// Output written right before exit must arrive before the Exit frame.
		{"printf 'last words'; exit 1", "last words", 1},
	}
	for _, tt := range tests {
		t.Run(tt.script, func(t *testing.T) {
			s := startSession(t, proto.SessionHeader{TTY: true, Argv: []string{"/bin/sh", "-c", tt.script}})
			code, msg := s.waitExit()
			if code != tt.wantCode || msg != "" {
				t.Errorf("exit (%d, %q), want (%d, \"\")", code, msg, tt.wantCode)
			}
			if !strings.Contains(s.out.String(), tt.wantOut) {
				t.Errorf("output %q does not contain %q", s.out.String(), tt.wantOut)
			}
		})
	}
}

func TestSessionStdin(t *testing.T) {
	s := startSession(t, proto.SessionHeader{TTY: true, Argv: []string{"/bin/sh", "-c", "read x; echo got:$x"}})
	// Enter in a terminal sends \r; the pty turns it into the \n that read expects.
	s.send(proto.FrameStdin, []byte("abc\r"))
	if code, _ := s.waitExit(); code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
	if !strings.Contains(s.out.String(), "got:abc") {
		t.Errorf("output %q does not contain got:abc", s.out.String())
	}
}

func TestSessionWindowSize(t *testing.T) {
	s := startSession(t, proto.SessionHeader{
		TTY:  true,
		Argv: []string{"/bin/sh", "-c", "stty size; read x; stty size"},
		Rows: 24, Cols: 80,
	})
	s.waitFor("24 80")
	s.send(proto.FrameResize, proto.EncodeResize(30, 100))
	s.send(proto.FrameStdin, []byte("\r"))
	s.waitExit()
	if !strings.Contains(s.out.String(), "30 100") {
		t.Errorf("output %q does not contain the resized 30 100", s.out.String())
	}
}

func TestSessionCtrlC(t *testing.T) {
	s := startSession(t, proto.SessionHeader{TTY: true, Argv: []string{"/bin/sh", "-c", "echo ready; exec sleep 10"}})
	s.waitFor("ready")
	time.Sleep(100 * time.Millisecond) // let exec replace the shell with sleep
	s.send(proto.FrameStdin, []byte{0x03})
	if code, _ := s.waitExit(); code != 130 {
		t.Errorf("exit %d, want 130 (128 + SIGINT)", code)
	}
}

func TestSessionBackgroundJobDoesNotHoldSession(t *testing.T) {
	start := time.Now()
	s := startSession(t, proto.SessionHeader{TTY: true, Argv: []string{"/bin/sh", "-c", "sleep 5 & echo done"}})
	if code, _ := s.waitExit(); code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("session took %v; the background sleep held it open", d)
	}
}

func TestSessionBadOpen(t *testing.T) {
	header := func(h proto.SessionHeader) []byte {
		h.Cwd = t.TempDir()
		b, _ := json.Marshal(h)
		return b
	}
	tests := []struct {
		name    string
		typ     proto.FrameType
		payload []byte
	}{
		{"first frame not open", proto.FrameStdin, []byte("ls\r")},
		{"header not json", proto.FrameOpen, []byte("{nope")},
		{"empty argv", proto.FrameOpen, header(proto.SessionHeader{})},
		{"unknown command", proto.FrameOpen, header(proto.SessionHeader{Argv: []string{"no-such-command-xyz"}})},
		{"unknown user", proto.FrameOpen, header(proto.SessionHeader{Argv: []string{"/bin/sh"}, User: "no-such-user-xyz"})},
		{"unknown group", proto.FrameOpen, header(proto.SessionHeader{Argv: []string{"/bin/sh"}, User: "root:no-such-group-xyz"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := startRaw(t, tt.typ, tt.payload)
			code, msg := s.waitExit()
			if code != -1 || msg == "" {
				t.Errorf("exit (%d, %q), want -1 with an error message", code, msg)
			}
		})
	}
}

func TestSessionHostDisconnect(t *testing.T) {
	s := startSession(t, proto.SessionHeader{TTY: true, Argv: []string{"/bin/sh", "-c", "echo ready; sleep 30"}})
	s.waitFor("ready")
	s.conn.Close()
	select {
	case <-s.done:
	case <-time.After(hangupGrace + 2*time.Second):
		t.Fatal("serveSession still running after the host disconnected")
	}
}

func TestFromHost(t *testing.T) {
	tests := []struct {
		name string
		addr net.Addr
		want bool
	}{
		{"the host", &vsock.Addr{ContextID: vsock.Host, Port: 1234}, true},
		{"guest loopback", &vsock.Addr{ContextID: vsock.Local, Port: 1234}, false},
		{"the guest's own CID", &vsock.Addr{ContextID: 3, Port: 1234}, false},
		{"the hypervisor", &vsock.Addr{ContextID: vsock.Hypervisor, Port: 1234}, false},
		{"not vsock at all", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}, false},
		{"no address", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fromHost(tt.addr); got != tt.want {
				t.Errorf("fromHost(%v) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
}

// When started with AGENTD_TEST_HELPER=1, the test binary reports who and
// where it is instead of running tests. The chroot test runs it inside a fake
// root: Go test binaries are static, so it needs nothing else there.
func TestMain(m *testing.M) {
	if os.Getenv("AGENTD_TEST_HELPER") == "1" {
		wd, _ := os.Getwd()
		groups, _ := os.Getgroups()
		_, marker := os.Stat("/i-am-the-chroot")
		fmt.Printf("uid=%d gid=%d groups=%v cwd=%s home=%s chroot=%v\n",
			os.Getuid(), os.Getgid(), groups, wd, os.Getenv("HOME"), marker == nil)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSessionPipes(t *testing.T) {
	tests := []struct {
		name, script, want string
		code               int
	}{
		{"stdout and stderr merged, no pty line endings", "echo out; echo err >&2; exit 2", "out\nerr\n", 2},
		{"stdin is not a terminal", "[ -t 0 ] && echo tty || echo notty", "notty\n", 0},
		{"background job does not hold the session", "sleep 5 & echo done", "done\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			s := startSession(t, proto.SessionHeader{Argv: []string{"/bin/sh", "-c", tt.script}})
			code, msg := s.waitExit()
			if code != tt.code || msg != "" || s.out.String() != tt.want {
				t.Errorf("exit (%d, %q) output %q; want exit %d output %q", code, msg, s.out.String(), tt.code, tt.want)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
}

func TestSessionEndOfInput(t *testing.T) {
	s := startSession(t, proto.SessionHeader{Argv: []string{"/bin/sh", "-c", "cat; echo end"}})
	s.send(proto.FrameStdin, []byte("abc"))
	s.send(proto.FrameStdin, []byte("def\n"))
	s.send(proto.FrameStdin, nil) // end of input: cat finishes
	if code, msg := s.waitExit(); code != 0 || s.out.String() != "abcdef\nend\n" {
		t.Errorf("exit (%d, %q) output %q", code, msg, s.out.String())
	}
}

func TestSessionResizeNeedsTTY(t *testing.T) {
	s := startSession(t, proto.SessionHeader{Argv: []string{"/bin/sh", "-c", "sleep 10"}})
	s.send(proto.FrameResize, proto.EncodeResize(30, 100))
	if code, msg := s.waitExit(); code != -1 || !strings.Contains(msg, "needs a session with a tty") {
		t.Errorf("exit (%d, %q), want -1 with a tty error", code, msg)
	}
}

// Needs root on Linux, so it only really runs under make test-guest.
func TestSessionChrootAndUser(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("needs root on Linux: run make test-guest")
	}
	root := fakeRoot(t, "root:x:0:0:root:/root:/bin/sh\nbuilder:x:1234:1234::/home/builder:/bin/sh\n",
		"root:x:0:\nbuilder:x:1234:\nextra:x:4321:builder\n")
	if err := os.Chmod(root, 0o755); err != nil { // t.TempDir is 0700: other users couldn't enter it
		t.Fatal(err)
	}
	for _, dir := range []string{"root", "home/builder"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "i-am-the-chroot"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	copyFile(t, os.Args[0], filepath.Join(root, "helper"))

	tests := []struct{ user, want string }{
		{"builder", "uid=1234 gid=1234 groups=[4321] cwd=/home/builder home=/home/builder chroot=true"},
		{"builder:extra", "uid=1234 gid=4321 groups=[4321] cwd=/home/builder home=/home/builder chroot=true"},
		{"root", "uid=0 gid=0 groups=[] cwd=/root home=/root chroot=true"},
	}
	for _, tt := range tests {
		t.Run(tt.user, func(t *testing.T) {
			// startRaw, not startSession: no Cwd, so the user's home must become the default.
			h, _ := json.Marshal(proto.SessionHeader{
				Argv: []string{"/helper"}, Env: []string{"AGENTD_TEST_HELPER=1"}, Root: root, User: tt.user,
			})
			s := startRaw(t, proto.FrameOpen, h)
			code, msg := s.waitExit()
			if code != 0 || strings.TrimSpace(s.out.String()) != tt.want {
				t.Errorf("exit (%d, %q)\n got  %s\n want %s", code, msg, strings.TrimSpace(s.out.String()), tt.want)
			}
		})
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
}

// A bare command name is found in the session's PATH, not agentd's own.
func TestSessionLooksUpInSessionPATH(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "only-here"), []byte("#!/bin/sh\necho found-in-session-path\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "not-executable"), []byte("#!/bin/sh\n"), 0o644)
	s := startSession(t, proto.SessionHeader{Argv: []string{"only-here"}, Env: []string{"PATH=/nonexistent:" + bin + ":/usr/bin:/bin"}})
	if code, msg := s.waitExit(); code != 0 || !strings.Contains(s.out.String(), "found-in-session-path") {
		t.Errorf("exit (%d, %q) output %q", code, msg, s.out.String())
	}
	s = startSession(t, proto.SessionHeader{Argv: []string{"not-executable"}, Env: []string{"PATH=" + bin}})
	if code, msg := s.waitExit(); code != -1 || !strings.Contains(msg, "not found in PATH") {
		t.Errorf("non-executable file: exit (%d, %q)", code, msg)
	}
}

func TestLookPath(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "home/claude/.local/bin"), 0o755)
	os.WriteFile(filepath.Join(root, "home/claude/.local/bin/claude"), []byte("x"), 0o755)
	// Looked up under root, returned as the path inside it.
	if p, err := lookPath("claude", []string{"PATH=/usr/bin:/home/claude/.local/bin"}, root); err != nil || p != "/home/claude/.local/bin/claude" {
		t.Errorf("got %q, %v", p, err)
	}
	if _, err := lookPath("claude", []string{"PATH=relative/bin:/usr/bin"}, root); err == nil {
		t.Error("found it via a relative PATH entry or outside the root")
	}
	if _, err := lookPath("claude", nil, root); err == nil {
		t.Error("found it with no PATH at all")
	}
}

func TestSessionSeparateStderr(t *testing.T) {
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/bin/sh", "-c", "echo out; echo err >&2; exit 4"}})
	if code, msg := s.waitExit(); code != 4 || msg != "" {
		t.Errorf("exit (%d, %q), want (4, \"\")", code, msg)
	}
	if !s.acked {
		t.Error("the Open frame wasn't answered with an empty stderr frame first")
	}
	if s.out.String() != "out\n" || s.errOut.String() != "err\n" {
		t.Errorf("stdout %q, stderr %q; want them apart", s.out.String(), s.errOut.String())
	}
}

// Without the header field the streams stay merged, and no stderr frame is sent.
func TestSessionMergedByDefault(t *testing.T) {
	s := startSession(t, proto.SessionHeader{Argv: []string{"/bin/sh", "-c", "echo out; echo err >&2"}})
	s.waitExit()
	if s.acked || s.errOut.Len() != 0 || !strings.Contains(s.out.String(), "err") {
		t.Errorf("stdout %q, stderr %q, acked %v; want one merged output", s.out.String(), s.errOut.String(), s.acked)
	}
}

// A failure to start still answers the Open frame first, so the host doesn't
// take the error for an older agentd.
func TestSessionSeparateStderrStartError(t *testing.T) {
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/nonexistent/program"}})
	if code, msg := s.waitExit(); code != -1 || msg == "" {
		t.Errorf("exit (%d, %q), want -1 and a message", code, msg)
	}
	if !s.acked {
		t.Error("no stderr frame before the error")
	}
}

func TestSessionSeparateStderrNeedsPipes(t *testing.T) {
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, TTY: true, Argv: []string{"/bin/sh", "-c", "true"}})
	if code, msg := s.waitExit(); code != -1 || !strings.Contains(msg, "tty") {
		t.Errorf("exit (%d, %q), want an error about the tty", code, msg)
	}
}

// catSession sends payload through cat in frames, ends the input and checks
// that the same bytes come back, with nothing on stderr.
func catSession(t *testing.T, payload []byte) {
	t.Helper()
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/bin/cat"}})
	go func() {
		for rest := payload; len(rest) > 0; {
			n := min(len(rest), 48*1024)
			if proto.WriteFrame(s.conn, proto.FrameStdin, rest[:n]) != nil {
				return
			}
			rest = rest[n:]
		}
		proto.WriteFrame(s.conn, proto.FrameStdin, nil)
	}()
	var got bytes.Buffer
	timeout := time.After(60 * time.Second)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatalf("connection closed after %d of %d bytes", got.Len(), len(payload))
			}
			switch f.typ {
			case proto.FrameStdout:
				got.Write(f.payload)
			case proto.FrameStderr:
				if len(f.payload) > 0 {
					t.Errorf("stderr: %q", f.payload)
				}
			case proto.FrameExit:
				if code, msg, _ := proto.DecodeExit(f.payload); code != 0 || msg != "" {
					t.Errorf("exit (%d, %q)", code, msg)
				}
				if !bytes.Equal(got.Bytes(), payload) {
					t.Errorf("got %d bytes back of %d sent, or other bytes", got.Len(), len(payload))
				}
				return
			}
		case <-timeout:
			t.Fatalf("timed out after %d of %d bytes", got.Len(), len(payload))
		}
	}
}

// Large binary payloads arrive whole and unchanged in both directions.
func TestSessionLargeBinaryPayload(t *testing.T) {
	payload := make([]byte, 8<<20)
	rand.Read(payload)
	catSession(t, payload)
}

func TestSessionsInParallel(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload := make([]byte, 1<<20+i*4099)
			rand.Read(payload)
			catSession(t, payload)
		}()
	}
	wg.Wait()
}

// Everything written before the exit arrives, even when the host reads slowly:
// the drain deadline counts from the last output, not from the exit.
func TestSessionOutputSurvivesSlowHost(t *testing.T) {
	const size = 512 * 1024
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/bin/sh", "-c", fmt.Sprintf("head -c %d /dev/zero", size)}})
	time.Sleep(4 * drainTimeout) // the process is done (or blocked on a full pipe) long before anything is read
	n := 0
	for f := range s.frames {
		time.Sleep(time.Millisecond)
		if f.typ == proto.FrameStdout {
			n += len(f.payload)
		}
		if f.typ == proto.FrameExit {
			break
		}
	}
	if n != size {
		t.Errorf("got %d bytes, want %d", n, size)
	}
}

// A background job that keeps writing to the pipe can't hold the session open
// past drainCap (waitExit fails the test if it does).
func TestSessionChattyBackgroundJobEnds(t *testing.T) {
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/bin/sh", "-c", "(while :; do echo x; sleep 0.02; done) & exit 7"}})
	if code, _ := s.waitExit(); code != 7 {
		t.Errorf("exit %d, want 7", code)
	}
}

// A process that stops reading its input still ends with its own exit code,
// whatever the host keeps sending.
func TestSessionInputAfterProcessClosedIt(t *testing.T) {
	s := startSession(t, proto.SessionHeader{SeparateStderr: true, Argv: []string{"/bin/sh", "-c", "exec <&-; sleep 0.3; exit 5"}})
	go func() {
		chunk := make([]byte, 32*1024)
		for range 200 {
			if proto.WriteFrame(s.conn, proto.FrameStdin, chunk) != nil {
				return
			}
		}
		proto.WriteFrame(s.conn, proto.FrameStdin, nil)
		proto.WriteFrame(s.conn, proto.FrameStdin, nil)
	}()
	if code, msg := s.waitExit(); code != 5 || msg != "" {
		t.Errorf("exit (%d, %q), want (5, \"\")", code, msg)
	}
}
