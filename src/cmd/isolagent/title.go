package main

import (
	"bytes"
	"io"
	"slices"
)

// The window title says a sandbox is on the other end: isolagent sets it when
// a session starts, and puts a label in front of every title the sandbox's
// programs set (Claude Code, a shell, vim all set their own).

const (
	// titlePush saves the terminal's title on its stack and titlePop brings it
	// back (xterm's XTWINOPS 22/23). Terminals without the stack ignore both;
	// the empty title before the pop leaves those with their default title.
	titlePush = "\x1b[22;0t"
	titlePop  = "\x1b]0;\x07\x1b[23;0t"
	// maxOSC is the longest OSC sequence held back while waiting for its end;
	// a longer one is passed through as it is.
	maxOSC = 4096
)

// sessionTitle is the title a session starts with, and the label in front of
// the sandbox's own titles.
func sessionTitle(name string) string {
	if name == "" {
		return "isolagent"
	}
	return "isolagent " + name
}

// titleTagger passes the sandbox's output on to w, with label in front of the
// window titles it sets (OSC 0 and OSC 2).
type titleTagger struct {
	w       io.Writer
	label   string
	pending []byte // an OSC sequence (or an ESC) cut off by the end of a write
}

func (t *titleTagger) Write(p []byte) (int, error) {
	data := append(t.pending, p...)
	t.pending = nil
	out := make([]byte, 0, len(data)+len(t.label)+2)
	for len(data) > 0 {
		i := bytes.IndexByte(data, 0x1b)
		if i < 0 {
			out = append(out, data...)
			break
		}
		out = append(out, data[:i]...)
		data = data[i:]
		if len(data) == 1 { // the next write says what this ESC starts
			t.pending = slices.Clone(data)
			break
		}
		if data[1] != ']' {
			out = append(out, data[0])
			data = data[1:]
			continue
		}
		body, term, ok := oscSplit(data)
		if !ok {
			if len(data) > maxOSC {
				out = append(out, data...)
			} else {
				t.pending = slices.Clone(data)
			}
			break
		}
		out = append(out, t.tag(body)...)
		out = append(out, term...)
		data = data[2+len(body)+len(term):]
	}
	if len(out) > 0 {
		if _, err := t.w.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// oscSplit splits the OSC sequence at the start of data (ESC ] ...) into its
// body and terminator: BEL or ST (ESC \). Another ESC cancels the sequence: it
// ends there, with no terminator. ok is false when the sequence goes on past
// data.
func oscSplit(data []byte) (body, term []byte, ok bool) {
	for j := 2; j < len(data); j++ {
		switch data[j] {
		case 0x07:
			return data[2:j], data[j : j+1], true
		case 0x1b:
			if j+1 == len(data) {
				return nil, nil, false
			}
			if data[j+1] == '\\' {
				return data[2:j], data[j : j+2], true
			}
			return data[2:j], nil, true
		}
	}
	return nil, nil, false
}

// tag returns ESC ] body, with the label in front of the title when body sets
// one.
func (t *titleTagger) tag(body []byte) []byte {
	out := []byte("\x1b]")
	for _, p := range []string{"0;", "2;"} {
		if title, ok := bytes.CutPrefix(body, []byte(p)); ok {
			out = append(out, p+t.label...)
			if len(title) > 0 {
				out = append(append(out, ": "...), title...)
			}
			return out
		}
	}
	return append(out, body...)
}
