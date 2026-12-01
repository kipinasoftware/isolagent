package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

func TestBuildPaths(t *testing.T) {
	root := t.TempDir()
	flavor := filepath.Join(t.TempDir(), "claude-sandbox")
	input := filepath.Join(root, "agentd")
	for _, f := range []string{filepath.Join(flavor, "Dockerfile"), input} {
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, nil, 0o644)
	}

	dockerfile, out, err := buildPaths(root, flavor, "", input)
	if err != nil || dockerfile != filepath.Join(flavor, "Dockerfile") || out != filepath.Join(imagesDir(), "claude-sandbox.ext4") {
		t.Errorf("got %s, %s, %v", dockerfile, out, err)
	}
	// A trailing slash on the flavor dir must not change the image name.
	if _, out, _ := buildPaths(root, flavor+"/", "", input); out != filepath.Join(imagesDir(), "claude-sandbox.ext4") {
		t.Errorf("with a trailing slash: output %s", out)
	}
	if _, out, _ := buildPaths(root, flavor, "/tmp/custom.ext4", input); out != "/tmp/custom.ext4" {
		t.Errorf("-o ignored: output %s", out)
	}
}

func TestBuildPathsRejects(t *testing.T) {
	root, empty := t.TempDir(), t.TempDir()
	flavor := t.TempDir()
	os.WriteFile(filepath.Join(flavor, "Dockerfile"), nil, 0o644)
	// The image name comes from the directory, so one that can't be a flavor
	// fails before the build.
	badName := filepath.Join(t.TempDir(), "kits")
	os.MkdirAll(badName, 0o755)
	os.WriteFile(filepath.Join(badName, "Dockerfile"), nil, 0o644)
	tests := []struct {
		name, dir string
		inputs    []string
		want      []string
	}{
		{"no Dockerfile", empty, nil, []string{"no Dockerfile in " + empty}},
		{"missing inputs", flavor, []string{filepath.Join(root, "bin/agentd"), filepath.Join(root, ".out/initrd.cpio")},
			[]string{"missing " + filepath.Join(root, "bin/agentd"), "missing " + filepath.Join(root, ".out/initrd.cpio"), "run make all"}},
		{"not a flavor name", badName, nil, []string{`flavor "kits": kits/ holds the kits`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := buildPaths(root, tt.dir, "", tt.inputs...)
			for _, w := range tt.want {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Errorf("got error %v, want it to contain %q", err, w)
				}
			}
		})
	}
	// -o names the image itself, so the directory's name doesn't matter.
	if _, out, err := buildPaths(root, badName, "/tmp/custom.ext4"); err != nil || out != "/tmp/custom.ext4" {
		t.Errorf("with -o: got %s, %v", out, err)
	}
}

// #49: build takes a flavor name like the other commands, found in
// flavors_dir; a directory still wins, and needs no config.
func TestFlavorDir(t *testing.T) {
	flavors := t.TempDir()
	os.MkdirAll(filepath.Join(flavors, "claude-sandbox"), 0o755)
	cfg := func() (*config.Config, error) { return &config.Config{FlavorsDir: flavors}, nil }
	noCfg := func() (*config.Config, error) { return nil, errors.New("flavors_dir isn't set") }

	if got, err := flavorDir("claude-sandbox", cfg); err != nil || got != filepath.Join(flavors, "claude-sandbox") {
		t.Errorf("by name: %q, %v", got, err)
	}
	dir := filepath.Join(t.TempDir(), "claude-mine")
	os.MkdirAll(dir, 0o755)
	if got, err := flavorDir(dir, noCfg); err != nil || got != dir {
		t.Errorf("a directory, no config: %q, %v", got, err)
	}
	// A directory of that name here wins over the flavor in flavors_dir.
	t.Chdir(t.TempDir())
	os.MkdirAll("claude-sandbox", 0o755)
	if got, err := flavorDir("claude-sandbox", cfg); err != nil || got != "claude-sandbox" {
		t.Errorf("a directory here: %q, %v", got, err)
	}
	for arg, want := range map[string]string{
		"claude-missing": "no flavor claude-missing",
		"not/a/dir":      "not a flavor name",
		"other-thing":    "no flavor other-thing", // agent-neutral, but there's no such folder
		"Other_thing":    "not a flavor name",
	} {
		if _, err := flavorDir(arg, cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", arg, err, want)
		}
	}
	if _, err := flavorDir("claude-python", noCfg); err == nil || !strings.Contains(err.Error(), "flavors_dir isn't set") {
		t.Errorf("a name without a config: %v", err)
	}
}

// The missing-image message names the command that builds that image.
func TestBuildCommand(t *testing.T) {
	plan := &instance.Plan{Flavor: flavor.Flavor{Name: "claude-python"}}
	for _, c := range []struct {
		o    sandboxOpts
		plan *instance.Plan
		want string
	}{
		{sandboxOpts{image: filepath.Join(imagesDir(), "claude-python.ext4")}, plan, "isolagent build claude-python"},
		{sandboxOpts{image: "/tmp/other.ext4"}, plan, "isolagent build <flavor>"},
		{sandboxOpts{image: "/x.ext4", projectFlavor: &flavor.Flavor{Name: "claude-dev"}}, plan, "isolagent build --project"},
		{sandboxOpts{image: "/x.ext4"}, nil, "isolagent build <flavor>"},
	} {
		if got := buildCommand(c.o, c.plan); got != c.want {
			t.Errorf("%+v: %q, want %q", c.o.image, got, c.want)
		}
	}
}
