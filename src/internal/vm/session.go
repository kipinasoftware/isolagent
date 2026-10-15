package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// RunSession runs one non-interactive session on conn: it sends h as the
// Open frame, streams stdin (if any) followed by end of input, and copies the
// output to out until the guest sends Exit. It returns the exit code; an error
// means the session itself failed (agentd refused it, or the connection broke),
// not that the command exited non-zero.
func RunSession(conn io.ReadWriter, h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error) {
	open, err := json.Marshal(h)
	if err != nil {
		return 0, err
	}
	if err := proto.WriteFrame(conn, proto.FrameOpen, open); err != nil {
		return 0, fmt.Errorf("open session: %w", err)
	}
	// Write errors are ignored here: a broken connection shows up in the read
	// loop below. A failure reading stdin is different: sending end of input
	// would make it look complete (a cut-off download would extract as a
	// smaller archive). So the error is recorded first, then the connection is
	// closed, which ends the read loop and the command in the guest.
	inputErr := make(chan error, 1)
	go func() {
		if stdin != nil {
			buf := make([]byte, 256*1024)
			for {
				n, err := stdin.Read(buf)
				if n > 0 && proto.WriteFrame(conn, proto.FrameStdin, buf[:n]) != nil {
					return
				}
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					inputErr <- err
					if c, ok := conn.(io.Closer); ok {
						c.Close()
					}
					return
				}
			}
		}
		_ = proto.WriteFrame(conn, proto.FrameStdin, nil) // end of input
	}()

	for {
		t, p, err := proto.ReadFrame(conn)
		if err != nil {
			select {
			case e := <-inputErr:
				return 0, fmt.Errorf("reading input: %w", e)
			default:
			}
		}
		if errors.Is(err, io.EOF) {
			return 0, errors.New("connection to the guest closed before the command exited")
		}
		if err != nil {
			return 0, err
		}
		switch t {
		case proto.FrameStdout:
			if _, err := out.Write(p); err != nil {
				return 0, err
			}
		case proto.FrameExit:
			code, msg, err := proto.DecodeExit(p)
			if err == nil && msg != "" {
				err = errors.New(msg)
			}
			return code, err
		default:
			return 0, fmt.Errorf("unexpected frame type %d from the guest", t)
		}
	}
}
