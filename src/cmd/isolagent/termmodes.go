package main

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// A program in the sandbox switches the host terminal into modes (bracketed
// paste, focus reports, the kitty keyboard protocol, ...) and switches them
// off again when it exits. If the session is cut short instead (isolagent down,
// a signal), it never gets to, and the host's shell is left with a terminal
// that sends it escape sequences it doesn't understand. modeTracker watches the
// output on its way to the terminal and, when the session is over, switches off
// whatever is still on.

// resettable are the private modes (CSI ? n h/l) that are off by default and
// that programs commonly turn on. Modes that are on by default (autowrap,
// cursor visibility) are left out: "resetting" them would break the terminal.
var resettable = []int{
	1,                                                 // application cursor keys
	66,                                                // application keypad
	9, 1000, 1001, 1002, 1003, 1005, 1006, 1015, 1016, // mouse reporting
	1004,           // focus reports
	1007,           // alternate scroll
	47, 1047, 1049, // alternate screen
	2004, // bracketed paste
	2026, // synchronized output
	2031, // colour scheme change reports
}

// maxPending is the longest escape sequence kept while waiting for its end.
const maxPending = 64

type modeTracker struct {
	w       io.Writer
	pending []byte // the start of an escape sequence cut off by the end of a write

	modes        []int // resettable modes now on, in the order they were set
	cursorHidden bool
	keypad       bool // ESC = (application keypad), undone by ESC >
	kittyPushes  int  // CSI > flags u, undone by CSI < u
	kittySet     bool // CSI = flags u with flags != 0
	otherKeys    bool // CSI > 4 ; n m (xterm modifyOtherKeys), undone by CSI > 4 m
}

func (t *modeTracker) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	t.scan(p[:n])
	return n, err
}

// scan follows the escape sequences in p, continuing one cut off by the
// previous write.
func (t *modeTracker) scan(p []byte) {
	data := p
	if len(t.pending) > 0 { // only a sequence cut off by the last write needs joining
		data = append(t.pending, p...)
	}
	t.pending = nil
	for i := 0; i < len(data); i++ {
		if data[i] != 0x1b {
			continue
		}
		rest := data[i+1:]
		if len(rest) == 0 {
			t.pending = slices.Clone(data[i:])
			return
		}
		switch rest[0] {
		case '=':
			t.keypad = true
			i++
		case '>':
			t.keypad = false
			i++
		case '[':
			j := 1
			for j < len(rest) && rest[j] >= 0x20 && rest[j] <= 0x3f { // parameter and intermediate bytes
				j++
			}
			if j == len(rest) { // the sequence goes on in the next write
				if len(data[i:]) <= maxPending {
					t.pending = slices.Clone(data[i:])
				}
				return
			}
			if rest[j] >= 0x40 && rest[j] <= 0x7e {
				t.csi(string(rest[1:j]), rest[j])
			}
			i += j + 1
		}
	}
}

// csi handles one control sequence: params are the bytes between "ESC [" and
// the final byte.
func (t *modeTracker) csi(params string, final byte) {
	switch {
	case final == 'h' || final == 'l':
		rest, ok := strings.CutPrefix(params, "?")
		if !ok {
			return
		}
		for _, f := range strings.Split(rest, ";") {
			if n, err := strconv.Atoi(f); err == nil {
				t.setMode(n, final == 'h')
			}
		}
	case final == 'u' && strings.HasPrefix(params, ">"):
		t.kittyPushes++
	case final == 'u' && strings.HasPrefix(params, "<"):
		n := 1
		if v, err := strconv.Atoi(params[1:]); err == nil && v > 0 {
			n = v
		}
		t.kittyPushes = max(0, t.kittyPushes-n)
	case final == 'u' && strings.HasPrefix(params, "="):
		flags, _, _ := strings.Cut(params[1:], ";")
		v, err := strconv.Atoi(flags)
		t.kittySet = err == nil && v != 0
	case final == 'm' && strings.HasPrefix(params, ">4"):
		_, value, _ := strings.Cut(params[1:], ";")
		t.otherKeys = value != "" && value != "0"
	}
}

func (t *modeTracker) setMode(n int, on bool) {
	if n == 25 { // DECTCEM: on by default, so only "hidden" needs undoing
		t.cursorHidden = !on
		return
	}
	if !slices.Contains(resettable, n) {
		return
	}
	t.modes = slices.DeleteFunc(t.modes, func(m int) bool { return m == n })
	if on {
		t.modes = append(t.modes, n)
	}
}

// restore switches off the modes still on, newest first. It writes nothing
// when the program cleaned up after itself.
func (t *modeTracker) restore() error {
	var b bytes.Buffer
	for ; t.kittyPushes > 0; t.kittyPushes-- {
		b.WriteString("\x1b[<u")
	}
	if t.kittySet {
		b.WriteString("\x1b[=0;1u")
	}
	if t.otherKeys {
		b.WriteString("\x1b[>4m")
	}
	if t.keypad {
		b.WriteString("\x1b>")
	}
	for i := len(t.modes) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "\x1b[?%dl", t.modes[i])
	}
	if t.cursorHidden {
		b.WriteString("\x1b[?25h")
	}
	*t = modeTracker{w: t.w}
	if b.Len() == 0 {
		return nil
	}
	_, err := t.w.Write(b.Bytes())
	return err
}
