package vm

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// fakeGuest plays agentd's side of one session: it reads the Open frame and
// all input up to end of input, then calls reply, which writes the answer.
type fakeGuest struct {
	header proto.SessionHeader
	input  bytes.Buffer
	frames []proto.FrameType // types of the frames it received after Open
	sawEnd bool              // got the end-of-input frame
}

func runFake(t *testing.T, h proto.SessionHeader, stdin io.Reader, reply func(c net.Conn, g *fakeGuest)) (*fakeGuest, int, string, error) {
	t.Helper()
	host, guest := net.Pipe()
	defer host.Close()
	g := &fakeGuest{}
	guestDone := make(chan struct{})
	go func() {
		defer close(guestDone)
		defer guest.Close()
		if _, p, err := proto.ReadFrame(guest); err != nil || json.Unmarshal(p, &g.header) != nil {
			return
		}
		for {
			typ, p, err := proto.ReadFrame(guest)
			if err != nil {
				return
			}
			g.frames = append(g.frames, typ)
			if typ == proto.FrameStdin && len(p) == 0 {
				g.sawEnd = true
				break
			}
			g.input.Write(p)
		}
		reply(guest, g)
	}()
	var out bytes.Buffer
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() { code, err := RunSession(host, h, stdin, &out); done <- result{code, err} }()
	var r result
	select {
	case r = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunSession hung")
	}
	host.Close()
	<-guestDone // g is only read once the fake guest is finished with it
	return g, r.code, out.String(), r.err
}

func TestRunSession(t *testing.T) {
	h := proto.SessionHeader{Argv: []string{"tar", "-x"}, Root: "/target", User: "claude"}
	g, code, out, err := runFake(t, h, strings.NewReader("archive bytes"), func(c net.Conn, g *fakeGuest) {
		proto.WriteFrame(c, proto.FrameStdout, []byte("got: "))
		proto.WriteFrame(c, proto.FrameStdout, g.input.Bytes())
		proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(3, ""))
	})
	if err != nil || code != 3 || out != "got: archive bytes" {
		t.Errorf("RunSession = (%d, %v), output %q", code, err, out)
	}
	if g.header.Root != "/target" || g.header.User != "claude" || g.header.Argv[0] != "tar" {
		t.Errorf("guest got header %+v", g.header)
	}
}

func TestRunSessionNoInput(t *testing.T) {
	// With no stdin, end of input is the only frame sent after Open.
	g, code, _, err := runFake(t, proto.SessionHeader{Argv: []string{"true"}}, nil, func(c net.Conn, g *fakeGuest) {
		proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(0, ""))
	})
	if err != nil || code != 0 || len(g.frames) != 1 || g.frames[0] != proto.FrameStdin {
		t.Errorf("RunSession = (%d, %v), guest received frames %v", code, err, g.frames)
	}
}

func TestRunSessionErrors(t *testing.T) {
	tests := []struct {
		name  string
		reply func(c net.Conn, g *fakeGuest)
		want  string
	}{
		{"agentd refuses the session", func(c net.Conn, g *fakeGuest) {
			proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(-1, `user "claude" not found`))
		}, `user "claude" not found`},
		{"connection closes before exit", func(c net.Conn, g *fakeGuest) {}, "closed before the command exited"},
		{"guest sends a host-only frame", func(c net.Conn, g *fakeGuest) {
			proto.WriteFrame(c, proto.FrameResize, proto.EncodeResize(1, 1))
		}, "unexpected frame type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, _, err := runFake(t, proto.SessionHeader{Argv: []string{"x"}}, nil, tt.reply)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// failingReader hands out some bytes, then fails like a broken download.
type failingReader struct{ sent bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "partial archive"), nil
	}
	return 0, errors.New("unexpected EOF from the registry")
}

// A failing input must fail the session, never look like a complete one.
func TestRunSessionInputError(t *testing.T) {
	g, _, _, err := runFake(t, proto.SessionHeader{Argv: []string{"tar", "-x"}}, &failingReader{}, func(c net.Conn, g *fakeGuest) {
		proto.WriteFrame(c, proto.FrameExit, proto.EncodeExit(0, ""))
	})
	if err == nil || !strings.Contains(err.Error(), "reading input: unexpected EOF from the registry") {
		t.Errorf("got error %v, want the input error", err)
	}
	if g.sawEnd {
		t.Error("the guest was told the input ended normally")
	}
	if g.input.String() != "partial archive" {
		t.Errorf("guest got %q", g.input.String())
	}
}
