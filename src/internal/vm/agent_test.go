package vm

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// fakeAgent plays agentd: it dials ln, sends Hello, then answers each request
// with answer(req). A nil answer closes the connection instead.
func fakeAgent(t *testing.T, ln net.Listener, answer func(proto.Request) *proto.Response) {
	t.Helper()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		defer c.Close()
		enc := json.NewEncoder(c)
		if enc.Encode(proto.Hello{Uptime: 0.04, Kernel: "6.18.35"}) != nil {
			return
		}
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			var req proto.Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			resp := answer(req)
			if resp == nil || enc.Encode(resp) != nil {
				return
			}
		}
	}()
}

func echoAgent(req proto.Request) *proto.Response {
	return &proto.Response{ID: req.ID, Output: req.Op + ":" + strings.Join(req.Argv, " ")}
}

func TestAcceptAgentHello(t *testing.T) {
	ln := listen(t)
	fakeAgent(t, ln, echoAgent)
	a, err := acceptAgent(ln, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if a.hello.Kernel != "6.18.35" || a.hello.Uptime != 0.04 {
		t.Errorf("hello = %+v", a.hello)
	}
}

func TestAcceptAgentTimeout(t *testing.T) {
	tests := []struct {
		name  string
		agent func(ln net.Listener)
	}{
		{"agent never connects", func(net.Listener) {}},
		{"agent connects but sends no hello", func(ln net.Listener) {
			c, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln := listen(t)
			tt.agent(ln)
			start := time.Now()
			if _, err := acceptAgent(ln, 100*time.Millisecond); err == nil {
				t.Fatal("got nil error")
			}
			if d := time.Since(start); d > time.Second {
				t.Errorf("gave up after %v, want about 100ms", d)
			}
		})
	}
}

func TestCall(t *testing.T) {
	ln := listen(t)
	fakeAgent(t, ln, echoAgent)
	a, err := acceptAgent(ln, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Two calls in a row: each must get its own response, with ids 1 and 2.
	for i, argv := range [][]string{{"uname", "-a"}, {"true"}} {
		resp, err := a.Call("exec", argv...)
		if err != nil {
			t.Fatal(err)
		}
		if want := "exec:" + strings.Join(argv, " "); resp.Output != want || resp.ID != i+1 {
			t.Errorf("call %d: got id %d output %q, want id %d output %q", i+1, resp.ID, resp.Output, i+1, want)
		}
	}
}

func TestCallErrors(t *testing.T) {
	tests := []struct {
		name   string
		answer func(proto.Request) *proto.Response
		want   string // substring of the error
	}{
		{"agent reports an error", func(req proto.Request) *proto.Response {
			return &proto.Response{ID: req.ID, Exit: -1, Error: "unknown op nope"}
		}, "unknown op nope"},
		{"response for another request", func(req proto.Request) *proto.Response {
			return &proto.Response{ID: req.ID + 7}
		}, "response id"},
		{"connection closed mid-call", func(proto.Request) *proto.Response { return nil }, "connection closed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln := listen(t)
			fakeAgent(t, ln, tt.answer)
			a, err := acceptAgent(ln, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := a.Call("nope"); done <- err }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("got error %v, want one containing %q", err, tt.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Call hung")
			}
		})
	}
}

// #23: a guest that reads requests but never answers mustn't hold Shutdown,
// nor a stuck earlier call (KeepClock's) that holds the lock.
func TestCallWithinGuestNeverAnswers(t *testing.T) {
	host, guest := net.Pipe()
	defer guest.Close()
	go func() { // reads every request, answers none
		sc := bufio.NewScanner(guest)
		for sc.Scan() {
		}
	}()
	a := &agent{conn: host, enc: json.NewEncoder(host), sc: bufio.NewScanner(host)}
	stuck := make(chan error, 1)
	go func() { _, err := a.Call("clock"); stuck <- err }() // holds a.mu, waiting
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	err := a.callWithin(100*time.Millisecond, "poweroff")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("callWithin: %v after %v", err, time.Since(start))
	}
	select {
	case err := <-stuck:
		if err == nil {
			t.Error("the stuck call succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Error("the stuck call is still waiting after the connection was closed")
	}
}
