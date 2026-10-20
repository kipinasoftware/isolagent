package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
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
		diag.SetOutput(io.Discard)
		log.SetOutput(os.Stderr)
		debug.SetCrashOutput(nil, debug.CrashOptions{})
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
