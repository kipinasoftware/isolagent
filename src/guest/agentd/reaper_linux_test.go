package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestReapOrphans(t *testing.T) {
	// An untracked child that exits becomes a zombie of this process, the
	// way an orphan becomes agentd's: the reaper must collect it.
	orphan := exec.Command("/bin/sh", "-c", "exit 0")
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	// A tracked child exits with 3: its own Wait must still see that.
	mine := exec.Command("/bin/sh", "-c", "exit 3")
	if err := startTracked(mine, mine.Start); err != nil {
		t.Fatal(err)
	}
	statePath := func(pid int) string { return "/proc/" + strconv.Itoa(pid) + "/stat" }
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, s1, _, _ := procStat(statePath(orphan.Process.Pid))
		_, s2, _, _ := procStat(statePath(mine.Process.Pid))
		if s1 == 'Z' && s2 == 'Z' {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if n := reapOrphans(os.Getpid()); n != 1 {
		t.Errorf("reaped %d, want just the orphan", n)
	}
	if _, err := os.Stat(statePath(orphan.Process.Pid)); err == nil {
		t.Error("the orphan is still a zombie")
	}
	var ee *exec.ExitError
	if err := waitTracked(mine); !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Errorf("tracked child's Wait: %v, want exit status 3", err)
	}
	if children.pids[mine.Process.Pid] {
		t.Error("still tracked after Wait")
	}
}

func TestProcStat(t *testing.T) {
	path := t.TempDir() + "/stat"
	os.WriteFile(path, []byte("123 (weird) name (x)) Z 1 123 123 0 -1\n"), 0o644)
	if pid, state, ppid, ok := procStat(path); !ok || pid != 123 || state != 'Z' || ppid != 1 {
		t.Errorf("got %d %c %d %v", pid, state, ppid, ok)
	}
}
