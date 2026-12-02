//go:build windows

package main

import (
	"io"
	"os"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// enableVT has the console interpret escape sequences (colors, the
// progress spinner, top's screen) in what isolagent writes to stdout and
// stderr. Windows Terminal does already; the classic console has to be
// asked. Output that isn't a console is left alone.
func enableVT() {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) == nil {
			_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
		}
	}
}

// openTerminal puts the console into raw mode for an interactive session:
// input as VT sequences (arrows, function keys) with nothing echoed or
// interpreted, Ctrl-C included, and output written as a terminal would,
// escape sequences interpreted and a line feed only moving down
// (DISABLE_NEWLINE_AUTO_RETURN): the guest's pty sends \r\n itself. It
// returns what to read the user's input from and how to put the console
// back.
func openTerminal(in, out *os.File) (input io.Reader, restore func(), err error) {
	fd := int(in.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, nil, err
	}
	h := windows.Handle(out.Fd())
	var mode uint32
	outConsole := windows.GetConsoleMode(h, &mode) == nil
	if outConsole {
		_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	}
	return &consoleReader{h: windows.Handle(fd)}, func() {
		if outConsole {
			_ = windows.SetConsoleMode(h, mode)
		}
		_ = term.Restore(fd, old)
	}, nil
}

// consoleReader reads console input as UTF-8, as os.File does, except that
// Ctrl-Z (0x1A) is passed on: os.File takes it for the end of input, as
// cmd.exe does, and the sandbox's shell would never get it.
type consoleReader struct {
	h       windows.Handle
	pending []byte // read, not yet returned
	high    uint16 // the first half of a surrogate pair cut off by the last read
}

func (r *consoleReader) Read(b []byte) (int, error) {
	for len(r.pending) == 0 {
		u := make([]uint16, 1024)
		var n uint32
		if err := windows.ReadConsole(r.h, &u[0], uint32(len(u)), &n, nil); err != nil {
			return 0, err
		}
		r.pending = r.decode(u[:n])
	}
	n := copy(b, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// decode turns UTF-16 from the console into UTF-8, keeping a trailing high
// surrogate for the next read, where its other half is.
func (r *consoleReader) decode(u []uint16) []byte {
	if r.high != 0 {
		u = append([]uint16{r.high}, u...)
		r.high = 0
	}
	if n := len(u); n > 0 && 0xD800 <= u[n-1] && u[n-1] < 0xDC00 {
		r.high = u[n-1]
		u = u[:n-1]
	}
	return []byte(string(utf16.Decode(u)))
}

// resizePoll is how often watchResize looks at the window's size.
const resizePoll = 200 * time.Millisecond

// watchResize tells, on changed, that the console's window was resized,
// until stop. Windows has no SIGWINCH, and the resize events the console
// queues are in its input, which the session reads as text, so the size is
// polled instead.
func watchResize(out *os.File) (changed <-chan struct{}, stop func()) {
	c := make(chan struct{}, 1)
	done := make(chan struct{})
	fd := int(out.Fd())
	go func() {
		t := time.NewTicker(resizePoll)
		defer t.Stop()
		rows, cols := termSize(fd)
		for {
			select {
			case <-t.C:
				if r, cl := termSize(fd); r != rows || cl != cols {
					rows, cols = r, cl
					select {
					case c <- struct{}{}:
					default:
					}
				}
			case <-done:
				return
			}
		}
	}()
	return c, func() { close(done) }
}
