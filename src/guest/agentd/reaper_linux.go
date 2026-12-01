package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// reapOrphans collects zombie processes whose parent is parent but that
// agentd didn't start itself. As PID 1, agentd inherits every orphan (e.g. a
// background job of a finished session); without this they'd pile up as
// zombies for the life of the sandbox. agentd's own children are left alone:
// reaping one would take its exit status away from its session.
func reapOrphans(parent int) (reaped int) {
	children.mu.Lock()
	defer children.mu.Unlock()
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, path := range stats {
		pid, state, ppid, ok := procStat(path)
		if !ok || state != 'Z' || ppid != parent || children.pids[pid] {
			continue
		}
		var ws unix.WaitStatus
		if p, err := unix.Wait4(pid, &ws, unix.WNOHANG, nil); err == nil && p == pid {
			reaped++
		}
	}
	return reaped
}

// liveProcs counts the processes in proc still running besides self:
// zombies have exited, and kernel threads (kthreadd, pid 2, and its
// children) aren't ours to wait for.
func liveProcs(proc string, self int) (n int) {
	stats, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", "stat"))
	for _, path := range stats {
		pid, state, ppid, ok := procStat(path)
		if ok && pid != self && pid != 2 && ppid != 2 && state != 'Z' {
			n++
		}
	}
	return n
}

// procStat reads a process's pid, state and parent from /proc/<pid>/stat:
// "pid (comm) S ppid ...". comm can hold spaces and parentheses, so the
// fields after it are found from the last ')'.
func procStat(path string) (pid int, state byte, ppid int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, 0, false
	}
	s := string(b)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return 0, 0, 0, false
	}
	pid, err1 := strconv.Atoi(strings.TrimSpace(s[:open]))
	f := strings.Fields(s[end+1:])
	if err1 != nil || len(f) < 2 || len(f[0]) != 1 {
		return 0, 0, 0, false
	}
	ppid, err2 := strconv.Atoi(f[1])
	return pid, f[0][0], ppid, err2 == nil
}

// startReaper reaps orphans whenever a child exits, and every few seconds in
// case a signal was missed.
func startReaper() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGCHLD)
	go func() {
		tick := time.NewTicker(5 * time.Second)
		for {
			select {
			case <-sig:
			case <-tick.C:
			}
			reapOrphans(os.Getpid())
		}
	}()
}
