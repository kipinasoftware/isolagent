package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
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

func TestPickFlavorWithImage(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	name := fs.String("flavor", "claude-sandbox", "")
	image := fs.String("image", "", "")
	if err := fs.Parse([]string{"--image", "/images/pi-sandbox.ext4"}); err != nil {
		t.Fatal(err)
	}
	var o sandboxOpts
	f, err := pickFlavor(fs, &o, hostEnv{cfg: &config.Config{}}, *name, *image, true)
	if err != nil || f.Name != "pi-sandbox" || o.image != *image {
		t.Fatalf("picked %q for image %q: %v", f.Name, o.image, err)
	}
}
