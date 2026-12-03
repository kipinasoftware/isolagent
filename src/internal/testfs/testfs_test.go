package testfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	Symlink(t, target, filepath.Join(dir, "link")) // skips here if the OS refuses
	if got, err := os.Readlink(filepath.Join(dir, "link")); err != nil || got != target {
		t.Errorf("readlink: %q, %v", got, err)
	}
}
