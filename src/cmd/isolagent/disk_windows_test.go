package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio/vhd"
)

// On Windows a run's clone is a differencing VHDX over the image, which
// takes a real VHDX to start from. (Creating one needs an elevated shell.)
func TestCloneImageVHDX(t *testing.T) {
	image := filepath.Join(t.TempDir(), "claude-sandbox"+diskExt)
	if err := vhd.CreateVhdx(image, 1, 1); err != nil {
		t.Skipf("can't create a VHDX here: %v", err)
	}
	clone, err := cloneImage(image, "isolagent build claude-sandbox")
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(clone)
	if filepath.Dir(clone) != filepath.Dir(image) || !strings.HasPrefix(base, ".claude-sandbox"+diskExt+".run-") || !strings.HasSuffix(base, cloneSuffix) {
		t.Errorf("clone at %s", clone)
	}
	if _, err := os.Stat(clone); err != nil {
		t.Error(err)
	}
}
