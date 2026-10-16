package main

import (
	"bytes"
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestSetUsage(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.String("flavor", "claude-sandbox", "the sandbox flavor")
	fs.Bool("c", false, "continue the newest agent session")
	fs.Uint("cpus", 4, "vCPUs")
	setUsage(fs)
	fs.Usage()
	s := out.String()
	for _, want := range []string{"usage: isolagent run [--flavor name]", "--flavor string", "the sandbox flavor (default claude-sandbox)", "  -c ", "--cpus uint", "(default 4)"} {
		if !strings.Contains(s, want) {
			t.Errorf("usage lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "\n  -flavor") || strings.Contains(s, "---") {
		t.Errorf("a long flag printed with one dash, or three:\n%s", s)
	}
}

func TestTopUsage(t *testing.T) {
	var out bytes.Buffer
	topUsage(&out)
	s := out.String()
	for _, c := range sortedNames() {
		if !strings.Contains(s, "\n  "+c+" ") {
			t.Errorf("top-level usage lacks %s", c)
		}
	}
	if !slices.Equal(sortedNames(), func() []string { n := slices.Clone(commandOrder); slices.Sort(n); return n }()) {
		t.Error("commandOrder and synopses disagree")
	}
	for _, c := range sortedNames() {
		if descriptions[c] == "" {
			t.Errorf("%s has no description", c)
		}
	}
	if strings.Contains(s, " -flavor") || strings.Contains(s, " -shell") || strings.Contains(s, " -summary") {
		t.Errorf("a long flag with one dash:\n%s", s)
	}
}

func TestColorOnlyOnTerminals(t *testing.T) {
	var out bytes.Buffer
	topUsage(&out)
	if strings.Contains(out.String(), "\033") {
		t.Errorf("escape codes written to a buffer:\n%s", out.String())
	}
	if useColor(&out) {
		t.Error("useColor true for a buffer")
	}
	if got := paint(false, bold, "x"); got != "x" {
		t.Errorf("paint(off) = %q", got)
	}
	if got := paint(true, bold, "x"); got != bold+"x"+reset {
		t.Errorf("paint(on) = %q", got)
	}
	if got := pad("ab", 4); got != "ab  " {
		t.Errorf("pad = %q", got)
	}
}
