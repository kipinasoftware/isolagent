package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if err != nil || dockerfile != filepath.Join(flavor, "Dockerfile") || out != filepath.Join(root, "images/claude-sandbox.ext4") {
		t.Errorf("got %s, %s, %v", dockerfile, out, err)
	}
	// A trailing slash on the flavor dir must not change the image name.
	if _, out, _ := buildPaths(root, flavor+"/", "", input); out != filepath.Join(root, "images/claude-sandbox.ext4") {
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
	badName := filepath.Join(t.TempDir(), "foo-bar")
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
		{"not a flavor name", badName, nil, []string{`flavor "foo-bar": the name must start with an agent`}},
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
