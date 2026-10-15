package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestProgress(t *testing.T) {
	var out bytes.Buffer
	p := startProgress(&out, true, "claude-sandbox-proj")
	p.Step("booting the VM")
	if s := out.String(); !strings.Contains(s, clearLine+spinnerFrames[0]+" claude-sandbox-proj: booting the VM (") {
		t.Errorf("after Step: %q", s)
	}
	// A log line clears the spinner, prints, and the spinner comes back below it.
	out.Reset()
	p.Write([]byte("isolagent: no Linear key\n"))
	s := out.String()
	i, j := strings.Index(s, "isolagent: no Linear key\n"), strings.LastIndex(s, "booting the VM")
	if !strings.HasPrefix(s, clearLine) || i < 0 || j < i {
		t.Errorf("after Write: %q", s)
	}
	// A partial line is completed before the redraw.
	out.Reset()
	p.Write([]byte("partial"))
	if s := out.String(); !strings.Contains(s, "partial\n"+clearLine) {
		t.Errorf("partial write: %q", s)
	}
	out.Reset()
	p.Finish("ready")
	s = out.String()
	if !strings.HasPrefix(s, clearLine) || !strings.HasPrefix(strings.TrimPrefix(s, clearLine), "claude-sandbox-proj: ready in ") || strings.Count(s, "\n") != 1 {
		t.Errorf("after Finish: %q", s)
	}
}

func TestProgressNotATerminal(t *testing.T) {
	var out bytes.Buffer
	p := startProgress(&out, false, "x")
	p.Step("booting the VM")
	p.Write([]byte("isolagent: note\n"))
	p.Finish("ready")
	if out.String() != "isolagent: note\n" {
		t.Errorf("non-tty output %q, want only the message", out.String())
	}
}

func TestShortCmd(t *testing.T) {
	if got := shortCmd("  npm   ci  "); got != "npm ci" {
		t.Errorf("got %q", got)
	}
	if got := shortCmd(strings.Repeat("x", 50)); len(got) != 40 || !strings.HasSuffix(got, "...") {
		t.Errorf("got %q", got)
	}
}
