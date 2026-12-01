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

func TestLiveProcs(t *testing.T) {
	proc := t.TempDir()
	write := func(pid int, stat string) {
		dir := proc + "/" + strconv.Itoa(pid)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/stat", []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(1, "1 (agentd) S 0 1 1")
	write(2, "2 (kthreadd) S 0 0 0")
	write(9, "9 (kworker/0:1) I 2 0 0")
	write(40, "40 (sh) Z 1 40 40")
	if n := liveProcs(proc, 1); n != 0 {
		t.Errorf("only agentd, kernel threads and a zombie: %d live", n)
	}
	write(50, "50 (Cursor (main)) S 1 50 50")
	write(51, "51 (zsh) S 50 50 50")
	if n := liveProcs(proc, 1); n != 2 {
		t.Errorf("Cursor and a shell: %d live, want 2", n)
	}
}
