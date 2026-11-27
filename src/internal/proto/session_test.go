package proto

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	frames := []struct {
		name    string
		typ     FrameType
		payload []byte
	}{
		{"open", FrameOpen, []byte(`{"argv":["sh"]}`)},
		{"stdin", FrameStdin, []byte("ls\r")},
		{"stdout with binary bytes", FrameStdout, []byte{0x1b, '[', '2', 'J', 0x00, 0xff}},
		{"resize", FrameResize, EncodeResize(24, 80)},
		{"exit", FrameExit, EncodeExit(0, "")},
		{"stderr", FrameStderr, []byte("warning\n")},
		{"empty payload", FrameStdout, nil},
		{"max size payload", FrameStdout, bytes.Repeat([]byte{'x'}, MaxFrame)},
	}

	// Write every frame into one stream, then read them back in order, the
	// way they'd arrive on a connection.
	var stream bytes.Buffer
	for _, f := range frames {
		if err := WriteFrame(&stream, f.typ, f.payload); err != nil {
			t.Fatalf("%s: write: %v", f.name, err)
		}
	}
	for _, f := range frames {
		typ, payload, err := ReadFrame(&stream)
		if err != nil {
			t.Fatalf("%s: read: %v", f.name, err)
		}
		if typ != f.typ || !bytes.Equal(payload, f.payload) {
			t.Errorf("%s: got type %d, %d bytes; want type %d, %d bytes", f.name, typ, len(payload), f.typ, len(f.payload))
		}
	}
	if _, _, err := ReadFrame(&stream); err != io.EOF {
		t.Errorf("read after last frame: got %v, want io.EOF", err)
	}
}

func TestWriteFrameRejects(t *testing.T) {
	tests := []struct {
		name    string
		typ     FrameType
		payload []byte
	}{
		{"type zero", 0, nil},
		{"type past the last one", FrameStderr + 1, nil},
		{"payload over max", FrameStdout, make([]byte, MaxFrame+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, tt.typ, tt.payload); err == nil {
				t.Fatal("got nil error")
			}
			if buf.Len() != 0 {
				t.Errorf("wrote %d bytes for a rejected frame", buf.Len())
			}
		})
	}
}

func TestReadFrameRejects(t *testing.T) {
	tests := []struct {
		name    string
		input   []byte
		wantErr error // nil means any error will do
	}{
		{"unknown type", []byte{0x09, 0, 0, 0, 0}, nil},
		{"length over max", []byte{byte(FrameStdout), 0x00, 0x10, 0x00, 0x01}, nil}, // MaxFrame+1
		{"cut inside header", []byte{byte(FrameStdout), 0}, io.ErrUnexpectedEOF},
		{"header but no payload", []byte{byte(FrameStdout), 0, 0, 0, 3}, io.ErrUnexpectedEOF},
		{"cut inside payload", []byte{byte(FrameStdout), 0, 0, 0, 3, 'a'}, io.ErrUnexpectedEOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := ReadFrame(bytes.NewReader(tt.input))
			if err == nil {
				t.Fatal("got nil error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("got %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// The guest's agentd is built into the initrd separately from the host
// binary, so a stale initrd could speak older field names. This pins them.
func TestSessionHeaderJSON(t *testing.T) {
	h := SessionHeader{Argv: []string{"/bin/sh", "-l"}, Env: []string{"TERM=xterm-256color"}, ExtraEnv: []string{"HTTP_PROXY=http://127.0.0.1:3128"}, User: "root", Cwd: "/root", Cmd: []string{"claude"}, TTY: true, Root: "/target", Rows: 24, Cols: 80}
	got, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"argv":["/bin/sh","-l"],"env":["TERM=xterm-256color"],"extra_env":["HTTP_PROXY=http://127.0.0.1:3128"],"user":"root","cwd":"/root","cmd":["claude"],"tty":true,"root":"/target","rows":24,"cols":80}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	var back SessionHeader
	if err := json.Unmarshal(got, &back); err != nil {
		t.Fatal(err)
	}
	if back.User != h.User || back.Cwd != h.Cwd || back.TTY != h.TTY || back.Root != h.Root || back.Rows != h.Rows || back.Cols != h.Cols || len(back.Argv) != 2 || len(back.Env) != 1 || len(back.ExtraEnv) != 1 {
		t.Errorf("round trip changed the header: %+v", back)
	}
}

func TestResizeRoundTrip(t *testing.T) {
	for _, tt := range []struct{ rows, cols uint16 }{{24, 80}, {0, 0}, {65535, 65535}, {1, 300}} {
		rows, cols, err := DecodeResize(EncodeResize(tt.rows, tt.cols))
		if err != nil || rows != tt.rows || cols != tt.cols {
			t.Errorf("%dx%d: got %dx%d, err %v", tt.rows, tt.cols, rows, cols, err)
		}
	}
}

func TestDecodeResizeRejects(t *testing.T) {
	for _, p := range [][]byte{nil, {0, 24, 0}, {0, 24, 0, 80, 0}} {
		if _, _, err := DecodeResize(p); err == nil {
			t.Errorf("%d bytes: got nil error", len(p))
		}
	}
}

func TestExitRoundTrip(t *testing.T) {
	tests := []struct {
		code int
		msg  string
	}{
		{0, ""},
		{1, ""},
		{130, ""}, // 128 + SIGINT: what a shell returns after Ctrl-C
		{-1, `exec: "nosuchcmd": executable file not found in $PATH`},
	}
	for _, tt := range tests {
		code, msg, err := DecodeExit(EncodeExit(tt.code, tt.msg))
		if err != nil || code != tt.code || msg != tt.msg {
			t.Errorf("(%d, %q): got (%d, %q), err %v", tt.code, tt.msg, code, msg, err)
		}
	}
}

func TestDecodeExitRejects(t *testing.T) {
	for _, p := range [][]byte{nil, {0}, {0, 0, 0}} {
		if _, _, err := DecodeExit(p); err == nil {
			t.Errorf("%d bytes: got nil error", len(p))
		}
	}
}
