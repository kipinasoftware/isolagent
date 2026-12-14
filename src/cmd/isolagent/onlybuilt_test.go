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
	tests := []struct {
		name      string
		args      []string
		wantName  string
		wantImage string
	}{
		{"claude image", []string{"--image", "/images/claude-python.ext4"}, "claude-python", "/images/claude-python.ext4"},
		{"opencode image", []string{"--image", "/images/opencode-sandbox.ext4"}, "opencode-sandbox", "/images/opencode-sandbox.ext4"},
		{"cursor image", []string{"--image", "/images/cursor-sandbox.ext4"}, "cursor-sandbox", "/images/cursor-sandbox.ext4"},
		{"agy image", []string{"--image", "/images/agy-sandbox.ext4"}, "agy-sandbox", "/images/agy-sandbox.ext4"},
		{"unknown prefix falls back to default", []string{"--image", "/tmp/test.ext4"}, "claude-sandbox", "/tmp/test.ext4"},
		{"invalid name falls back to default", []string{"--image", "/tmp/My_Image.ext4"}, "claude-sandbox", "/tmp/My_Image.ext4"},
		{"explicit flavor wins over image", []string{"--flavor", "opencode-sandbox", "--image", "/images/agy-sandbox.ext4"}, "opencode-sandbox", "/images/agy-sandbox.ext4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("run", flag.ContinueOnError)
			name := fs.String("flavor", "claude-sandbox", "")
			image := fs.String("image", "", "")
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			var o sandboxOpts
			f, err := pickFlavor(fs, &o, hostEnv{cfg: &config.Config{}}, *name, *image, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f.Name != tt.wantName || o.image != tt.wantImage {
				t.Errorf("got flavor %q, image %q; want %q, %q", f.Name, o.image, tt.wantName, tt.wantImage)
			}
		})
	}
}
