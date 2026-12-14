package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestTitleTagger(t *testing.T) {
	tests := []struct {
		name   string
		writes []string
		want   string
	}{
		{"plain text", []string{"hello\r\n", "\x1b[1;32mgreen\x1b[0m"}, "hello\r\n\x1b[1;32mgreen\x1b[0m"},
		{"OSC 0 with BEL", []string{"a\x1b]0;Claude Code\x07b"}, "a\x1b]0;isolagent x: Claude Code\x07b"},
		{"OSC 2 with ST", []string{"\x1b]2;vim\x1b\\"}, "\x1b]2;isolagent x: vim\x1b\\"},
		{"empty title", []string{"\x1b]2;\x07"}, "\x1b]2;isolagent x\x07"},
		{"icon name only is left alone", []string{"\x1b]1;icon\x07"}, "\x1b]1;icon\x07"},
		{"other OSC is left alone", []string{"\x1b]8;;https://e.x\x07link\x1b]8;;\x07"}, "\x1b]8;;https://e.x\x07link\x1b]8;;\x07"},
		{"split inside the title", []string{"\x1b]0;Cla", "ude\x07"}, "\x1b]0;isolagent x: Claude\x07"},
		{"split right after ESC", []string{"ab\x1b", "]2;t\x07"}, "ab\x1b]2;isolagent x: t\x07"},
		{"split inside ST", []string{"\x1b]2;t\x1b", "\\z"}, "\x1b]2;isolagent x: t\x1b\\z"},
		{"lone ESC then CSI", []string{"\x1b", "[?2004h"}, "\x1b[?2004h"},
		{"ESC ESC ]", []string{"\x1b\x1b]2;t\x07"}, "\x1b\x1b]2;isolagent x: t\x07"},
		{"cancelled by another ESC", []string{"\x1b]2;t\x1b[0m"}, "\x1b]2;isolagent x: t\x1b[0m"},
		{"two titles in one write", []string{"\x1b]0;a\x07\x1b]2;b\x07"}, "\x1b]0;isolagent x: a\x07\x1b]2;isolagent x: b\x07"},
		{"too long is passed through", []string{"\x1b]2;" + strings.Repeat("y", maxOSC), "\x07"}, "\x1b]2;" + strings.Repeat("y", maxOSC) + "\x07"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			tr := &titleTagger{w: &out, label: "isolagent x"}
			for _, w := range tt.writes {
				if n, err := tr.Write([]byte(w)); err != nil || n != len(w) {
					t.Fatalf("Write = %d, %v", n, err)
				}
			}
			if got := out.String(); got != tt.want {
				t.Errorf("output %q, want %q", got, tt.want)
			}
		})
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("gone") }

func TestTitleTaggerWriteError(t *testing.T) {
	tr := &titleTagger{w: failWriter{}, label: "l"}
	if n, err := tr.Write([]byte("x")); err == nil || n != 0 {
		t.Fatalf("Write = %d, %v, want 0 and an error", n, err)
	}
}

func TestSessionTitle(t *testing.T) {
	if got := sessionTitle(""); got != "isolagent" {
		t.Errorf("sessionTitle(\"\") = %q", got)
	}
	if got := sessionTitle("claude-web"); got != "isolagent claude-web" {
		t.Errorf("sessionTitle = %q", got)
	}
}
