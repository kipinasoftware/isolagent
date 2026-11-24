package main

import (
	"errors"
	"strconv"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// parseProcStat fills the CPU fields of s from /proc/stat.
func parseProcStat(data string, s *proto.Stats) error {
	found := false
	for line := range strings.Lines(data) {
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
		case f[0] == "cpu":
			// user nice system idle iowait irq softirq steal [guest guest_nice]:
			// guest time is already counted in user and nice.
			for i, v := range f[1:min(len(f), 9)] {
				n, err := strconv.ParseUint(v, 10, 64)
				if err != nil {
					return err
				}
				s.CPUTotal += n
				if i == 3 || i == 4 {
					s.CPUIdle += n
				}
			}
			found = true
		case strings.HasPrefix(f[0], "cpu"):
			s.CPUs++
		}
	}
	if !found {
		return errors.New("/proc/stat has no cpu line")
	}
	return nil
}

// parseMeminfo fills the memory fields of s from /proc/meminfo. Kernels
// before 3.14 have no MemAvailable; MemFree is the closest there is.
func parseMeminfo(data string, s *proto.Stats) error {
	kb := map[string]uint64{}
	for line := range strings.Lines(data) {
		name, rest, ok := strings.Cut(line, ":")
		f := strings.Fields(rest)
		if !ok || len(f) == 0 {
			continue
		}
		if n, err := strconv.ParseUint(f[0], 10, 64); err == nil {
			kb[name] = n
		}
	}
	total, ok := kb["MemTotal"]
	if !ok {
		return errors.New("/proc/meminfo has no MemTotal")
	}
	avail, ok := kb["MemAvailable"]
	if !ok {
		avail = kb["MemFree"]
	}
	s.MemTotal, s.MemAvail = total<<10, avail<<10
	return nil
}

// parseLoadavg fills Load1 and Procs from /proc/loadavg:
// "0.52 0.58 0.59 2/215 12345".
func parseLoadavg(data string, s *proto.Stats) error {
	f := strings.Fields(data)
	if len(f) < 4 {
		return errors.New("short /proc/loadavg")
	}
	l, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return err
	}
	_, total, _ := strings.Cut(f[3], "/")
	n, err := strconv.Atoi(total)
	if err != nil {
		return err
	}
	s.Load1, s.Procs = l, n
	return nil
}

// maxCmd caps a process's command line in procs answers.
const maxCmd = 256

// parseProcPidStat reads a /proc/<pid>/stat line: the name, CPU ticks
// (utime + stime) and resident pages. The name is in parentheses and may
// itself hold spaces and parentheses, so fields count from the last ")".
func parseProcPidStat(data string) (name string, ticks, rssPages uint64, err error) {
	open, close := strings.IndexByte(data, '('), strings.LastIndexByte(data, ')')
	if open < 0 || close < open {
		return "", 0, 0, errors.New("bad /proc/<pid>/stat")
	}
	f := strings.Fields(data[close+1:])
	// f[0] is field 3 (state): utime is 14, stime 15, rss 24.
	if len(f) < 22 {
		return "", 0, 0, errors.New("short /proc/<pid>/stat")
	}
	var n [3]uint64
	for i, idx := range []int{11, 12, 21} {
		if n[i], err = strconv.ParseUint(f[idx], 10, 64); err != nil {
			return "", 0, 0, err
		}
	}
	return data[open+1 : close], n[0] + n[1], n[2], nil
}

// cmdline turns /proc/<pid>/cmdline's NUL-separated args into one line of at
// most maxCmd bytes.
func cmdline(data []byte) string {
	s := strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", " "))
	if len(s) > maxCmd {
		s = s[:maxCmd]
	}
	return strings.ToValidUTF8(s, "")
}
