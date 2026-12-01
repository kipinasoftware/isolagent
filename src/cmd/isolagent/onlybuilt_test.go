package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnlyBuiltFlavor(t *testing.T) {
	dir := t.TempDir()
	touch := func(n string) { os.WriteFile(filepath.Join(dir, n), nil, 0o644) }
	if got := onlyBuiltFlavor(dir, "claude-sandbox"); got != "" {
		t.Errorf("nothing built: got %q", got)
	}
	touch("cursor-sandbox.ext4")
	touch(".cursor-sandbox.ext4.run-42")
	touch("claude-dev-0a1b2c3d.ext4")
	touch("claude-dev-0a1b2c3d.ext4.flavor")
	if got := onlyBuiltFlavor(dir, "claude-sandbox"); got != "cursor-sandbox" {
		t.Errorf("only cursor built: got %q", got)
	}
	touch("opencode-sandbox.ext4")
	if got := onlyBuiltFlavor(dir, "claude-sandbox"); got != "" {
		t.Errorf("two built: got %q", got)
	}
	touch("claude-sandbox.ext4")
	if got := onlyBuiltFlavor(dir, "claude-sandbox"); got != "" {
		t.Errorf("default built: got %q", got)
	}
}
