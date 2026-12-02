//go:build !windows

package main

import (
	"os/exec"
	"sync"
)

// children tracks the processes agentd started itself, so the PID 1 reaper
// (reaper_linux.go) leaves them to their own Wait and only collects orphans.
var children = struct {
	mu   sync.Mutex // held across start + track, and while the reaper scans
	pids map[int]bool
}{pids: map[int]bool{}}

// startTracked runs start (cmd.Start, or pty.Start) and records the child's
// pid in the same step, so the reaper can never see it untracked.
func startTracked(cmd *exec.Cmd, start func() error) error {
	children.mu.Lock()
	defer children.mu.Unlock()
	if err := start(); err != nil {
		return err
	}
	children.pids[cmd.Process.Pid] = true
	return nil
}

// waitTracked waits for a tracked child, then stops tracking it.
func waitTracked(cmd *exec.Cmd) error {
	err := cmd.Wait()
	children.mu.Lock()
	delete(children.pids, cmd.Process.Pid)
	children.mu.Unlock()
	return err
}
