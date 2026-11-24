package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

func TestParseProcStat(t *testing.T) {
	data := `cpu  100 5 50 800 20 1 2 3 7 0
cpu0 50 2 25 400 10 0 1 1 3 0
cpu1 50 3 25 400 10 1 1 2 4 0
intr 12345
ctxt 678
`
	var s proto.Stats
	if err := parseProcStat(data, &s); err != nil {
		t.Fatal(err)
	}
	// guest columns are left out: already in user.
	if s.CPUs != 2 || s.CPUTotal != 981 || s.CPUIdle != 820 {
		t.Errorf("got %+v", s)
	}
	if err := parseProcStat("intr 1\n", &s); err == nil {
		t.Error("no cpu line accepted")
	}
	if err := parseProcStat("cpu 1 x 3\n", &proto.Stats{}); err == nil {
		t.Error("bad number accepted")
	}
}

func TestParseMeminfo(t *testing.T) {
	var s proto.Stats
	if err := parseMeminfo("MemTotal:  4000 kB\nMemFree:  1000 kB\nMemAvailable: 3000 kB\n", &s); err != nil {
		t.Fatal(err)
	}
	if s.MemTotal != 4000<<10 || s.MemAvail != 3000<<10 {
		t.Errorf("got %+v", s)
	}
	// No MemAvailable: MemFree stands in.
	if err := parseMeminfo("MemTotal: 4000 kB\nMemFree: 1000 kB\n", &s); err != nil || s.MemAvail != 1000<<10 {
		t.Errorf("fallback: %+v %v", s, err)
	}
	if err := parseMeminfo("MemFree: 1 kB\n", &s); err == nil {
		t.Error("no MemTotal accepted")
	}
}

func TestParseLoadavg(t *testing.T) {
	var s proto.Stats
	if err := parseLoadavg("0.52 0.58 0.59 2/215 12345\n", &s); err != nil {
		t.Fatal(err)
	}
	if s.Load1 != 0.52 || s.Procs != 215 {
		t.Errorf("got %+v", s)
	}
	if err := parseLoadavg("0.5 0.5\n", &s); err == nil {
		t.Error("short line accepted")
	}
}

func TestParseProcPidStat(t *testing.T) {
	// A name with spaces and parentheses, as a process can set.
	line := "1234 (my (odd) proc) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 1 0 100 10485760 2560 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	name, ticks, rss, err := parseProcPidStat(line)
	if err != nil || name != "my (odd) proc" || ticks != 300 || rss != 2560 {
		t.Errorf("got %q %d %d %v", name, ticks, rss, err)
	}
	for _, bad := range []string{"", "1234 (x) S 1 2", "1 x) (y S"} {
		if _, _, _, err := parseProcPidStat(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCmdline(t *testing.T) {
	if got := cmdline([]byte("node\x00/usr/bin/claude\x00--resume\x00")); got != "node /usr/bin/claude --resume" {
		t.Errorf("got %q", got)
	}
	if got := cmdline([]byte(strings.Repeat("ä", 200))); len(got) > maxCmd || !utf8.ValidString(got) {
		t.Errorf("long: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}
