package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// testRelay runs relay against a fake guest on the other end of an in-memory
// connection. The test plays the guest: it reads what relay sent from frames
// and answers with send.
type testRelay struct {
	t      *testing.T
	guest  net.Conn
	frames chan frame       // frames relay sent, in order
	stdin  *io.PipeWriter   // what the user "types"
	resize chan winsize     // window size changes
	stdout bytes.Buffer     // what relay wrote to the screen; read only after done
	done   chan relayResult // relay's return values
}

type frame struct {
	typ     proto.FrameType
	payload []byte
}

type relayResult struct {
	code int
	msg  string
	err  error
}

func startRelay(t *testing.T, h proto.SessionHeader) *testRelay {
	t.Helper()
	host, guest := net.Pipe()
	stdinR, stdinW := io.Pipe()
	r := &testRelay{
		t: t, guest: guest, stdin: stdinW,
		frames: make(chan frame, 64), resize: make(chan winsize), done: make(chan relayResult, 1),
	}
	t.Cleanup(func() { host.Close(); guest.Close(); stdinW.Close() })
	go func() {
		defer close(r.frames)
		for {
			typ, p, err := proto.ReadFrame(guest)
			if err != nil {
				return
			}
			r.frames <- frame{typ, p}
		}
	}()
	go func() {
		code, msg, err := relay(host, h, stdinR, &r.stdout, r.resize)
		r.done <- relayResult{code, msg, err}
	}()
	return r
}

// next returns the next frame relay sent.
func (r *testRelay) next() frame {
	r.t.Helper()
	select {
	case f, ok := <-r.frames:
		if !ok {
			r.t.Fatal("relay closed the connection")
		}
		return f
	case <-time.After(2 * time.Second):
		r.t.Fatal("timed out waiting for a frame from relay")
	}
	return frame{}
}

func (r *testRelay) send(typ proto.FrameType, payload []byte) {
	r.t.Helper()
	if err := proto.WriteFrame(r.guest, typ, payload); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRelay) wait() relayResult {
	r.t.Helper()
	select {
	case res := <-r.done:
		return res
	case <-time.After(2 * time.Second):
		r.t.Fatal("relay did not return")
	}
	return relayResult{}
}

func TestRelaySendsOpenFirst(t *testing.T) {
	r := startRelay(t, proto.SessionHeader{Argv: []string{"/bin/sh", "-l"}, Rows: 50, Cols: 200})
	f := r.next()
	if f.typ != proto.FrameOpen {
		t.Fatalf("first frame type %d, want open", f.typ)
	}
	var h proto.SessionHeader
	if err := json.Unmarshal(f.payload, &h); err != nil {
		t.Fatal(err)
	}
	if strings.Join(h.Argv, " ") != "/bin/sh -l" || h.Rows != 50 || h.Cols != 200 {
		t.Errorf("open header = %+v", h)
	}
	r.send(proto.FrameExit, proto.EncodeExit(0, ""))
	if res := r.wait(); res.err != nil || res.code != 0 {
		t.Errorf("relay returned %+v", res)
	}
}

func TestRelayForwardsInput(t *testing.T) {
	r := startRelay(t, proto.SessionHeader{Argv: []string{"sh"}})
	r.next() // open

	r.stdin.Write([]byte("ls\r"))
	if f := r.next(); f.typ != proto.FrameStdin || string(f.payload) != "ls\r" {
		t.Errorf("got frame type %d %q, want stdin \"ls\\r\"", f.typ, f.payload)
	}

	r.resize <- winsize{30, 100}
	f := r.next()
	rows, cols, err := proto.DecodeResize(f.payload)
	if f.typ != proto.FrameResize || err != nil || rows != 30 || cols != 100 {
		t.Errorf("got frame type %d size %dx%d (err %v), want resize 30x100", f.typ, rows, cols, err)
	}

	r.send(proto.FrameExit, proto.EncodeExit(0, ""))
	r.wait()
}

func TestRelayOutputAndExit(t *testing.T) {
	tests := []struct {
		name    string
		output  [][]byte
		code    int
		msg     string
		wantOut string
	}{
		{"exit code passes through", [][]byte{[]byte("hello\r\n")}, 3, "", "hello\r\n"},
		{"binary output unchanged", [][]byte{{0x1b, '[', '2', 'J'}, {0x00, 0xff}}, 0, "", "\x1b[2J\x00\xff"},
		{"guest error message", nil, -1, `exec: "nosuch": not found`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := startRelay(t, proto.SessionHeader{Argv: []string{"sh"}})
			r.next() // open
			for _, out := range tt.output {
				r.send(proto.FrameStdout, out)
			}
			r.send(proto.FrameExit, proto.EncodeExit(tt.code, tt.msg))
			res := r.wait()
			if res.err != nil || res.code != tt.code || res.msg != tt.msg {
				t.Errorf("relay returned %+v, want code %d msg %q", res, tt.code, tt.msg)
			}
			if r.stdout.String() != tt.wantOut {
				t.Errorf("stdout %q, want %q", r.stdout.String(), tt.wantOut)
			}
		})
	}
}

func TestRelayErrors(t *testing.T) {
	tests := []struct {
		name  string
		guest func(r *testRelay)
		want  string
	}{
		{"connection closed without exit", func(r *testRelay) { r.guest.Close() }, "closed before the shell exited"},
		{"guest sends a host-only frame", func(r *testRelay) { r.send(proto.FrameStdin, []byte("x")) }, "unexpected frame type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := startRelay(t, proto.SessionHeader{Argv: []string{"sh"}})
			r.next() // open
			tt.guest(r)
			if res := r.wait(); res.err == nil || !strings.Contains(res.err.Error(), tt.want) {
				t.Errorf("got error %v, want one containing %q", res.err, tt.want)
			}
		})
	}
}
