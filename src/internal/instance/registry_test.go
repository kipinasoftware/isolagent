package instance

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude-sandbox-x")
	l, ok, err := TryLock(dir)
	if err != nil || !ok {
		t.Fatalf("first lock: %v %v", ok, err)
	}
	if _, ok, _ := TryLock(dir); ok {
		t.Error("a second lock succeeded while the first is held")
	}
	if !Running(dir) {
		t.Error("not running while locked")
	}
	l.Release()
	if Running(dir) {
		t.Error("running after release")
	}
}

// The OS releases the lock when its holder dies, even with kill -9.
func TestLockFreedByKill(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude-sandbox-x")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(), "ISOLAGENT_LOCK_HELPER="+dir)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	out.Read(buf) // the helper prints "locked" once it holds the lock
	if !Running(dir) {
		t.Fatal("not running while the helper holds the lock")
	}
	cmd.Process.Kill()
	cmd.Wait()
	if Running(dir) {
		t.Error("still running after the holder was killed")
	}
}

func TestLockHelper(t *testing.T) {
	dir := os.Getenv("ISOLAGENT_LOCK_HELPER")
	if dir == "" {
		t.Skip("helper for TestLockFreedByKill")
	}
	if _, ok, err := TryLock(dir); !ok || err != nil {
		os.Exit(1)
	}
	os.Stdout.WriteString("locked")
	time.Sleep(time.Minute)
}

func TestInfo(t *testing.T) {
	dir := t.TempDir()
	want := Info{Name: "claude-sandbox-x", Flavor: "claude-sandbox", Workdir: "/Users/me/x", PID: 42, Started: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC),
		GuestWorkdir: "/work", StateDir: "/data/state/claude-sandbox", Shares: []ShareInfo{{Host: "/Users/me/x", Guest: "/work"}, {Host: "/Users/me/docs", Guest: "/Users/me/docs", ReadOnly: true}}}
	if err := WriteInfo(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadInfo(dir)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := ReadInfo(t.TempDir()); err == nil {
		t.Error("reading a missing info file succeeded")
	}
}

func TestSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets in a 0700 folder; Windows keeps them in the user's own temp folder")
	}
	dir := filepath.Join(t.TempDir(), "s")
	long := "claude-sandbox-" + strings.Repeat("x", 80)
	p, err := socketPathIn(dir, long)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("socket dir mode %v", fi.Mode().Perm())
	}
	if filepath.Dir(p) != dir || !strings.HasSuffix(p, ".sock") || len(filepath.Base(p)) != 21 {
		t.Errorf("path %s: want <dir>/<16 hex>.sock however long the name", p)
	}
	if p2, _ := socketPathIn(dir, long); p2 != p {
		t.Error("not stable for the same name")
	}
	if p3, _ := socketPathIn(dir, "claude-sandbox-other"); p3 == p {
		t.Error("two names share a socket")
	}
	if sp, err := SocketPath("claude-sandbox-isolagent"); err != nil || len(sp) >= 104 {
		t.Errorf("real socket path %q (%d bytes), %v; must stay under 104", sp, len(sp), err)
	}
}

func TestSocketPathRejectsUnsafeDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits don't apply on Windows")
	}
	base := t.TempDir()
	open := filepath.Join(base, "open")
	os.Mkdir(open, 0o755)
	os.Chmod(open, 0o755)
	target := filepath.Join(base, "target")
	os.Mkdir(target, 0o700)
	link := filepath.Join(base, "link")
	os.Symlink(target, link)
	for _, dir := range []string{open, link} {
		if _, err := socketPathIn(dir, "x"); err == nil || !strings.Contains(err.Error(), "private directory") {
			t.Errorf("%s: got %v", dir, err)
		}
	}
}

func TestListAndPrune(t *testing.T) {
	cfg := t.TempDir()
	running := Dir(cfg, "claude-sandbox-running")
	stopped := Dir(cfg, "claude-sandbox-stopped")
	l, _, _ := TryLock(running)
	defer l.Release()
	WriteInfo(running, Info{Name: "claude-sandbox-running", PID: os.Getpid()})
	os.MkdirAll(stopped, 0o700)
	WriteInfo(stopped, Info{Name: "claude-sandbox-stopped", PID: 999999}) // left behind by a crash
	os.WriteFile(filepath.Join(stopped, "egress.log"), []byte("history\n"), 0o600)

	entries, err := List(cfg)
	if err != nil || len(entries) != 2 {
		t.Fatalf("list %+v, %v", entries, err)
	}
	if !entries[0].Running || entries[0].Info.PID != os.Getpid() || entries[1].Running {
		t.Errorf("list %+v", entries)
	}
	pruned, err := PruneStale(cfg)
	if err != nil || !slices.Equal(pruned, []string{"claude-sandbox-stopped"}) {
		t.Errorf("pruned %v, %v", pruned, err)
	}
	if _, err := os.Stat(filepath.Join(stopped, "instance.json")); err == nil {
		t.Error("stale info file still there")
	}
	if _, err := os.Stat(filepath.Join(stopped, "egress.log")); err != nil {
		t.Error("the egress log was removed; it should stay")
	}
	if _, err := ReadInfo(running); err != nil {
		t.Error("prune touched a running instance")
	}
}

func TestOrphanClones(t *testing.T) {
	dir := t.TempDir()
	dead := exitedPID(t)
	names := []string{
		".claude-sandbox.ext4.run-" + strconv.Itoa(os.Getpid()), // this process: alive
		".claude-sandbox.ext4.run-" + strconv.Itoa(dead),        // gone
		"claude-sandbox.ext4",                                   // the image itself
	}
	for _, n := range names {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	got, err := OrphanClones(dir)
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, names[1])}) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestOrphanVMDirs(t *testing.T) {
	tmp := t.TempDir()
	deadPID, myPID := strconv.Itoa(exitedPID(t)), strconv.Itoa(os.Getpid())

	mkdir := func(name string) string {
		p := filepath.Join(tmp, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(p, "vsock.sock"), nil, 0o600)
		return p
	}
	orphan := mkdir("isolagent-vm-" + deadPID + "-1234")
	mkdir("isolagent-vm-" + myPID + "-5678") // a running supervisor's: kept
	mkdir("isolagent-vm-" + deadPID)         // not the naming scheme (no random part)
	mkdir("something-else-" + deadPID + "-1")
	// A file with a matching name, and a symlink to a directory elsewhere.
	os.WriteFile(filepath.Join(tmp, "isolagent-vm-"+deadPID+"-file"), nil, 0o600)
	elsewhere := t.TempDir()
	os.WriteFile(filepath.Join(elsewhere, "precious"), []byte("keep"), 0o600)
	if err := os.Symlink(elsewhere, filepath.Join(tmp, "isolagent-vm-"+deadPID+"-link")); err != nil {
		t.Logf("without the symlink case: %v", err) // Windows, unelevated and without Developer Mode
	}

	got, err := OrphanVMDirs(tmp)
	if err != nil || !slices.Equal(got, []string{orphan}) {
		t.Errorf("got %v, %v; want only %s", got, err, orphan)
	}
	if b, _ := os.ReadFile(filepath.Join(elsewhere, "precious")); string(b) != "keep" {
		t.Error("the symlink's target was touched")
	}
}

func TestOrphanVMDirsMissingTempDir(t *testing.T) {
	if _, err := OrphanVMDirs(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("no error for a temp dir that doesn't exist")
	}
}

// #44: a config of its own has its own sockets; your own config's don't move.
func TestSocketPathPerConfig(t *testing.T) {
	t.Setenv("ISOLAGENT_CONFIG", "")
	own, err := SocketPath("claude-sandbox-app")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ISOLAGENT_CONFIG", filepath.Join(t.TempDir(), "isolagent.toml"))
	sep, err := SocketPath("claude-sandbox-app")
	if err != nil || sep == own || filepath.Dir(sep) != filepath.Dir(own) {
		t.Errorf("own %s, separate config %s, %v", own, sep, err)
	}
}

// exitedPID runs a process that exits at once and returns its pid, which is
// free afterwards. The process is this test binary running no tests: Windows
// has no true(1).
func exitedPID(t *testing.T) int {
	t.Helper()
	dead := exec.Command(os.Args[0], "-test.run=^$")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	return dead.Process.Pid
}
