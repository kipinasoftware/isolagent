package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

type winsize struct{ rows, cols uint16 }

// relay runs the host side of one session on conn: it sends h as the Open
// frame, then copies stdin into Stdin frames and each size from resize into a
// Resize frame, and writes Stdout frames to stdout, until the guest sends
// Exit. It returns the Exit frame's code and message.
//
// The stdin and resize goroutines stop when stdin ends, resize is closed, or
// conn is closed; the caller owns all three.
func relay(conn io.ReadWriter, h proto.SessionHeader, stdin io.Reader, stdout io.Writer, resize <-chan winsize) (code int, msg string, err error) {
	open, err := json.Marshal(h)
	if err != nil {
		return 0, "", err
	}
	if err := proto.WriteFrame(conn, proto.FrameOpen, open); err != nil {
		return 0, "", fmt.Errorf("open session: %w", err)
	}

	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := stdin.Read(buf)
			if n > 0 && proto.WriteFrame(conn, proto.FrameStdin, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for ws := range resize {
			if proto.WriteFrame(conn, proto.FrameResize, proto.EncodeResize(ws.rows, ws.cols)) != nil {
				return
			}
		}
	}()

	for {
		t, p, err := proto.ReadFrame(conn)
		if errors.Is(err, io.EOF) {
			return 0, "", errors.New("connection to the guest closed before the shell exited")
		}
		if err != nil {
			return 0, "", err
		}
		switch t {
		case proto.FrameStdout:
			if _, err := stdout.Write(p); err != nil {
				return 0, "", err
			}
		case proto.FrameExit:
			return proto.DecodeExit(p)
		default:
			return 0, "", fmt.Errorf("unexpected frame type %d from the guest", t)
		}
	}
}
