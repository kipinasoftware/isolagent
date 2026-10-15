package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestModeTrackerRestore(t *testing.T) {
	tests := []struct {
		name   string
		writes []string
		want   string // what restore writes
	}{
		{"nothing special", []string{"hello\r\n", "\x1b[1;32mgreen\x1b[0m"}, ""},
		{"cleaned up after itself", []string{"\x1b[?2004h", "text", "\x1b[?2004l"}, ""},
		{"left bracketed paste and focus reports on: newest first", []string{"\x1b[?2004h", "\x1b[?1004h"}, "\x1b[?1004l\x1b[?2004l"},
		{"several modes in one sequence", []string{"\x1b[?1000;1006h"}, "\x1b[?1006l\x1b[?1000l"},
		{"one of two turned off", []string{"\x1b[?1000;1006h\x1b[?1000l"}, "\x1b[?1006l"},
		{"turned on twice, reset once", []string{"\x1b[?2004h\x1b[?1004h\x1b[?2004h"}, "\x1b[?2004l\x1b[?1004l"},
		{"alternate screen", []string{"\x1b[?1049h", "full-screen text"}, "\x1b[?1049l"},
		{"colour scheme reports", []string{"\x1b[?2031h"}, "\x1b[?2031l"},
		{"modes that are on by default are left alone", []string{"\x1b[?7l", "\x1b[?12l"}, ""},
		{"unknown modes are left alone", []string{"\x1b[?9999h"}, ""},
		{"cursor hidden", []string{"\x1b[?25l"}, "\x1b[?25h"},
		{"cursor hidden and shown again", []string{"\x1b[?25l", "\x1b[?25h"}, ""},
		{"sequence split across writes", []string{"\x1b[?20", "04h"}, "\x1b[?2004l"},
		{"split right after ESC", []string{"abc\x1b", "[?2004h"}, "\x1b[?2004l"},
		{"split after the bracket", []string{"\x1b[", "?1004h"}, "\x1b[?1004l"},
		{"a lone ESC is no sequence", []string{"\x1b", "x"}, ""},
		{"OSC title is ignored", []string{"\x1b]0;?2004h\x07"}, ""},
		{"ANSI mode (no question mark) is ignored", []string{"\x1b[4h"}, ""},
		{"kitty keyboard: two pushes, one pop", []string{"\x1b[>1u", "\x1b[>31u", "\x1b[<u"}, "\x1b[<u"},
		{"kitty keyboard: popped by count", []string{"\x1b[>1u\x1b[>1u\x1b[>1u", "\x1b[<2u"}, "\x1b[<u"},
		{"kitty keyboard: popped completely", []string{"\x1b[>1u\x1b[<1u"}, ""},
		{"kitty keyboard: more pops than pushes", []string{"\x1b[<5u"}, ""},
		{"kitty keyboard: the query is not a push", []string{"\x1b[?u"}, ""},
		{"kitty keyboard: flags set directly", []string{"\x1b[=5;1u"}, "\x1b[=0;1u"},
		{"kitty keyboard: flags set to zero", []string{"\x1b[=5;1u\x1b[=0;1u"}, ""},
		{"modifyOtherKeys on", []string{"\x1b[>4;2m"}, "\x1b[>4m"},
		{"modifyOtherKeys reset", []string{"\x1b[>4;2m\x1b[>4m"}, ""},
		{"modifyOtherKeys disabled with 0", []string{"\x1b[>4;2m\x1b[>4;0m"}, ""},
		{"other >m sequences are ignored", []string{"\x1b[>1;2m"}, ""},
		{"application keypad", []string{"\x1b="}, "\x1b>"},
		{"application keypad switched off", []string{"\x1b=\x1b>"}, ""},
		{"all at once", []string{"\x1b[?1049h\x1b[?25l\x1b[>1u\x1b[?2004h"}, "\x1b[<u\x1b[?2004l\x1b[?1049l\x1b[?25h"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			tr := &modeTracker{w: &out}
			for _, w := range tt.writes {
				if n, err := tr.Write([]byte(w)); err != nil || n != len(w) {
					t.Fatalf("Write = %d, %v", n, err)
				}
			}
			written := out.String()
			if want := strings.Join(tt.writes, ""); written != want {
				t.Fatalf("output was changed on its way through: %q, want %q", written, want)
			}
			if err := tr.restore(); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimPrefix(out.String(), written); got != tt.want {
				t.Errorf("restore wrote %q, want %q", got, tt.want)
			}
			// Done once: a second restore has nothing left to undo.
			before := out.Len()
			if err := tr.restore(); err != nil || out.Len() != before {
				t.Errorf("second restore wrote %q, %v", out.String()[before:], err)
			}
		})
	}
}

type failingWriter struct{ n int }

func (f failingWriter) Write(p []byte) (int, error) { return f.n, errors.New("terminal gone") }

// Only what reached the terminal counts: a mode switch that wasn't written
// isn't on.
func TestModeTrackerFollowsWhatWasWritten(t *testing.T) {
	tr := &modeTracker{w: failingWriter{n: 0}}
	n, err := tr.Write([]byte("\x1b[?2004h"))
	if err == nil || n != 0 {
		t.Fatalf("Write = %d, %v; want the writer's error", n, err)
	}
	if len(tr.modes) != 0 {
		t.Errorf("tracked %v for output that was never written", tr.modes)
	}
}

func TestModeTrackerPendingIsBounded(t *testing.T) {
	tr := &modeTracker{w: &bytes.Buffer{}}
	tr.Write([]byte("\x1b[" + strings.Repeat("1", 1000))) // never ends
	if len(tr.pending) > maxPending {
		t.Errorf("kept %d bytes of an endless sequence", len(tr.pending))
	}
}
