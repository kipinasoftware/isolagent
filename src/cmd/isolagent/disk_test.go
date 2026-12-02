package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCloneImage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a clone is a differencing VHDX there: see TestCloneImageVHDX")
	}
	image := filepath.Join(t.TempDir(), "claude-sandbox.ext4")
	if err := os.WriteFile(image, []byte("pristine"), 0o644); err != nil {
		t.Fatal(err)
	}
	clone, err := cloneImage(image, "isolagent build claude-sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(clone) != filepath.Dir(image) || !strings.HasPrefix(filepath.Base(clone), ".claude-sandbox.ext4.run-") {
		t.Errorf("clone at %s", clone)
	}
	if b, _ := os.ReadFile(clone); string(b) != "pristine" {
		t.Errorf("clone holds %q", b)
	}
	// A run writes to its clone; the image must not change.
	if err := os.WriteFile(clone, []byte("changed by a run"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(image); string(b) != "pristine" {
		t.Errorf("writing the clone changed the image to %q", b)
	}
}

func TestCloneImageMissing(t *testing.T) {
	_, err := cloneImage(filepath.Join(t.TempDir(), "nope.ext4"), "isolagent build claude-sandbox")
	if err == nil {
		t.Fatal("cloned an image that doesn't exist")
	}
	if !strings.Contains(err.Error(), "`isolagent build claude-sandbox`") {
		t.Errorf("error doesn't say how to build the image: %v", err)
	}
}
