package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/testfs"
)

func TestCheckWritable(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "git/project")
	safe := filepath.Join(home, ".config/isolagent")
	mustWrite := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(project, "README.md"))
	mustWrite(filepath.Join(project, "config.toml"))
	mustWrite(filepath.Join(project, "flavors/claude-sandbox/isolagent.toml"))
	mustWrite(filepath.Join(safe, "config.toml"))
	mustWrite(filepath.Join(safe, "flavors/claude-sandbox/isolagent.toml"))
	mustWrite(filepath.Join(project, "kits/node/isolagent.toml"))
	// A second flavors_dir outside the project whose kits/ links into it.
	mustWrite(filepath.Join(home, "linked/claude-sandbox/isolagent.toml"))
	testfs.Symlink(t, filepath.Join(project, "kits"), filepath.Join(home, "linked/kits"))

	plan := func(flavorsDir string) *instance.Plan {
		t.Helper()
		f, err := flavor.Get("claude-sandbox", &config.Config{FlavorsDir: flavorsDir})
		if err != nil {
			t.Fatal(err)
		}
		p, err := instance.NewPlan(project, home, t.TempDir(), f)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, c := range []struct {
		name, config, flavorsDir string
		fromFlavorsDir           bool
		want                     string // part of the error, or "" for none
	}{
		{"both outside", filepath.Join(safe, "config.toml"), filepath.Join(safe, "flavors"), true, ""},
		{"config in the project", filepath.Join(project, "config.toml"), filepath.Join(safe, "flavors"), true, "[secrets] commands"},
		{"flavors_dir in the project", filepath.Join(safe, "config.toml"), filepath.Join(project, "flavors"), true, "allow list"},
		{"kits linked into the project", filepath.Join(safe, "config.toml"), filepath.Join(home, "linked"), true, "allow list"},
		{"a project's own flavor", filepath.Join(safe, "config.toml"), filepath.Join(project, "flavors"), false, ""},
		{"a project's own flavor, config in the project", filepath.Join(project, "config.toml"), filepath.Join(project, "flavors"), false, "[secrets] commands"},
	} {
		err := checkWritable(plan(c.flavorsDir), c.config, c.fromFlavorsDir)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want an error about %q", c.name, err, c.want)
		}
	}
}
