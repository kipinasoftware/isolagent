package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// SessionHeader is the JSON payload of the FrameOpen frame: what to run, how,
// and the starting window size.
type SessionHeader struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env,omitempty"` // "KEY=value", same form as os/exec's Cmd.Env
	// ExtraEnv is added on top of the env, replacing keys it already has. It
	// adds to an image's default env instead of replacing it, e.g. HTTP_PROXY.
	ExtraEnv []string `json:"extra_env,omitempty"`
	User     string   `json:"user,omitempty"` // Docker USER form: name, uid, name:group or uid:gid
	Cwd      string   `json:"cwd,omitempty"`
	// Cmd replaces the image's CMD but keeps its ENTRYPOINT when Argv is
	// empty, like docker run <image> <cmd>.
	Cmd []string `json:"cmd,omitempty"`
	// TTY runs the process under a pty, for interactive use. Without it the
	// process gets plain pipes, as in a docker build, and Resize is an error.
	TTY  bool   `json:"tty,omitempty"`
	Root string `json:"root,omitempty"` // chroot into this directory first; User is looked up there
	// SeparateStderr keeps the process's stderr apart from its stdout, in
	// FrameStderr frames, for a caller that parses stdout. Without a TTY only.
	// An agentd that knows it (FeatureStderr in its Hello) answers the Open
	// frame with an empty FrameStderr before anything else, so a host can tell
	// it from an older one, which would merge the two without saying so.
	SeparateStderr bool   `json:"separate_stderr,omitempty"`
	Rows           uint16 `json:"rows"`
	Cols           uint16 `json:"cols"`
}

// SessionPort is the vsock port agentd listens on for pty sessions. Each
// session is its own connection, carrying frames in both directions.
const SessionPort = 1026

// FrameType says what a frame's payload holds.
type FrameType byte

const (
	FrameOpen   FrameType = iota + 1 // host → guest, first frame: the session header
	FrameStdin                       // host → guest: raw input bytes; an empty payload means end of input
	FrameStdout                      // guest → host: raw terminal output
	FrameResize                      // host → guest: new window size
	FrameExit                        // guest → host, last frame: exit code and optional error
	FrameStderr                      // guest → host: raw stderr, in a session with SeparateStderr
)

// MaxFrame caps a frame's payload, so a corrupt length field can't make the
// reader allocate gigabytes. Real frames are a few KiB.
const MaxFrame = 1 << 20

// A frame is a 1-byte type, a 4-byte big-endian payload length, then the payload.
const frameHeaderLen = 5

// WriteFrame sends one frame with a single Write. Go's network and file
// connections serialize whole Writes, so goroutines sharing a connection
// can't interleave halves of their frames.
func WriteFrame(w io.Writer, t FrameType, payload []byte) error {
	if !t.valid() {
		return fmt.Errorf("unknown frame type %d", t)
	}
	if len(payload) > MaxFrame {
		return fmt.Errorf("frame payload of %d bytes exceeds %d", len(payload), MaxFrame)
	}
	buf := make([]byte, frameHeaderLen+len(payload))
	buf[0] = byte(t)
	binary.BigEndian.PutUint32(buf[1:frameHeaderLen], uint32(len(payload))) // #nosec G115 -- len(payload) <= MaxFrame, checked above
	copy(buf[frameHeaderLen:], payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads one frame. It returns io.EOF only when the connection closes
// cleanly between frames; a close in the middle of a frame is io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (FrameType, []byte, error) {
	var hdr [frameHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	t := FrameType(hdr[0])
	n := binary.BigEndian.Uint32(hdr[1:])
	if !t.valid() {
		return 0, nil, fmt.Errorf("unknown frame type %d", t)
	}
	if n > MaxFrame {
		return 0, nil, fmt.Errorf("frame payload of %d bytes exceeds %d", n, MaxFrame)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF // the header arrived, so the frame was cut short
		}
		return 0, nil, err
	}
	return t, payload, nil
}

func (t FrameType) valid() bool { return t >= FrameOpen && t <= FrameStderr }

// EncodeResize builds a FrameResize payload: rows then cols, 2 bytes each.
func EncodeResize(rows, cols uint16) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, rows), cols)
}

func DecodeResize(p []byte) (rows, cols uint16, err error) {
	if len(p) != 4 {
		return 0, 0, fmt.Errorf("resize payload is %d bytes, want 4", len(p))
	}
	return binary.BigEndian.Uint16(p[:2]), binary.BigEndian.Uint16(p[2:]), nil
}

// EncodeExit builds a FrameExit payload: the exit code as a 4-byte signed
// integer, then an optional error message (e.g. the command wasn't found).
func EncodeExit(code int, msg string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(int32(code))), msg...) // #nosec G115 -- exit codes fit in int32; the wire format is a 4-byte signed integer
}

func DecodeExit(p []byte) (code int, msg string, err error) {
	if len(p) < 4 {
		return 0, "", fmt.Errorf("exit payload is %d bytes, want at least 4", len(p))
	}
	return int(int32(binary.BigEndian.Uint32(p[:4]))), string(p[4:]), nil // #nosec G115 -- reinterprets the 4 wire bytes as the signed exit code EncodeExit wrote
}
