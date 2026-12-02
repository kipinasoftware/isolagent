package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestOpenDiagRotatesAndTees(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"supervisor.log", "console.log"} {
		os.WriteFile(filepath.Join(dir, n), []byte("old "+n), 0o600)
	}
	t.Cleanup(func() {
		debug.SetCrashOutput(nil, debug.CrashOptions{})
		// Windows won't remove the temp dir with the log still open.
		if c, ok := diag.Writer().(io.Closer); ok {
			c.Close()
		}
		diag.SetOutput(io.Discard)
		log.SetOutput(os.Stderr)
	})
	log.SetOutput(io.Discard)
	if err := openDiag(dir, true); err != nil {
		t.Fatal(err)
	}
	log.Print("hello")
	for n, want := range map[string]string{"supervisor.prev.log": "old supervisor.log", "console.prev.log": "old console.log", "supervisor.log": "hello"} {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		if !strings.Contains(string(b), want) {
			t.Errorf("%s = %q, want it to contain %q", n, b, want)
		}
	}
}

// A console log goes in a fresh private directory, never at a name another
// local user could predict and plant in a shared temp dir.
func TestTempLog(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	a, err := tempLog("console.log")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := tempLog("console.log")
	defer os.RemoveAll(filepath.Dir(a))
	defer os.RemoveAll(filepath.Dir(b))
	if filepath.Dir(a) == filepath.Dir(b) || filepath.Base(a) != "console.log" {
		t.Errorf("got %s and %s", a, b)
	}
	fi, err := os.Stat(filepath.Dir(a))
	if err != nil || !fi.IsDir() || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700) {
		t.Errorf("dir %v %v, want a 0700 directory", fi, err)
	}
}
