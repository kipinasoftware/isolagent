package main

import (
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// readStats samples the guest for isolagent top.
func readStats() (proto.Stats, error) {
	var s proto.Stats
	for _, p := range []struct {
		path  string
		parse func(string, *proto.Stats) error
	}{
		{"/proc/stat", parseProcStat},
		{"/proc/meminfo", parseMeminfo},
		{"/proc/loadavg", parseLoadavg},
	} {
		data, err := os.ReadFile(p.path)
		if err == nil {
			err = p.parse(string(data), &s)
		}
		if err != nil {
			return s, fmt.Errorf("%s: %w", p.path, err)
		}
	}
	var fs unix.Statfs_t
	if err := unix.Statfs("/", &fs); err != nil {
		return s, fmt.Errorf("statfs /: %w", err)
	}
	s.DiskTotal, s.DiskFree = fs.Blocks*uint64(fs.Bsize), fs.Bavail*uint64(fs.Bsize) // #nosec G115 -- the kernel's block size is positive
	return s, nil
}

// maxProcs caps a procs answer.
const maxProcs = 2000

// readProcs lists the guest's processes for isolagent top. Processes that
// exit while it reads are skipped.
func readProcs() (proto.Procs, error) {
	var p proto.Procs
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return p, err
	}
	var s proto.Stats
	if err := parseProcStat(string(data), &s); err != nil {
		return p, err
	}
	p.CPUs, p.CPUTotal = s.CPUs, s.CPUTotal
	des, err := os.ReadDir("/proc")
	if err != nil {
		return p, err
	}
	page := uint64(os.Getpagesize()) // #nosec G115 -- the page size is positive
	for _, de := range des {
		pid, err := strconv.Atoi(de.Name())
		if err != nil || len(p.List) >= maxProcs {
			continue
		}
		dir := "/proc/" + de.Name()
		stat, err := os.ReadFile(dir + "/stat")
		if err != nil {
			continue
		}
		name, ticks, rss, err := parseProcPidStat(string(stat))
		if err != nil {
			continue
		}
		cmd, _ := os.ReadFile(dir + "/cmdline")
		p.List = append(p.List, proto.Proc{PID: pid, Name: name, Cmd: cmdline(cmd), RSS: rss * page, Ticks: ticks})
	}
	return p, nil
}
