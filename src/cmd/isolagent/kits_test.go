package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/testfs"
)

// writeKit makes kits/<name>/ in kitsDir with the given files.
func writeKit(t *testing.T, kitsDir, name string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(kitsDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKitsBuildRecordAndStale(t *testing.T) {
	kitsDir := t.TempDir()
	writeKit(t, kitsDir, "node", map[string]string{
		"Dockerfile":     "RUN apt-get install -y nodejs\n",
		"isolagent.toml": "allow = [\".npmjs.org\"]\ntunnel_ports = [9229]\nsetup = [\"node -v\"]\nenv = [\"NODE_ENV=development\"]\n",
	})
	writeKit(t, kitsDir, "gh", map[string]string{"isolagent.toml": "allow = [\"api.github.com\"]\n"})

	kits, man, err := snapshotKits(kitsDir, []string{"node", "gh"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(kits) != 2 || kits[0].Name != "node" || kits[0].SHA256 == "" || kits[0].SHA256 != man[0].SHA256 {
		t.Fatalf("kits %+v, manifest %+v", kits, man)
	}
	// The build reads a copy, not the folder the user keeps editing.
	if filepath.Dir(kits[0].Dir) == kitsDir {
		t.Errorf("kit dir %s is the original", kits[0].Dir)
	}
	if !slices.Equal(kitRules(man), []string{".npmjs.org", "api.github.com"}) || !slices.Equal(kitPorts(man), []int{9229}) ||
		!slices.Equal(kitSetup(man), []string{"node -v"}) || !slices.Equal(kitEnv(man), []string{"NODE_ENV=development"}) {
		t.Errorf("manifest %+v", man)
	}

	img := filepath.Join(t.TempDir(), "claude-sandbox.ext4")
	if err := writeKits(img, man); err != nil {
		t.Fatal(err)
	}
	got, err := readKits(img)
	if err != nil || !slices.EqualFunc(got, man, func(a, b kitManifest) bool { return a.Name == b.Name && a.SHA256 == b.SHA256 }) {
		t.Fatalf("read back %+v, %v", got, err)
	}

	if why := staleKits(got, []string{"node", "gh"}, kitsDir); why != "" {
		t.Errorf("fresh image reported stale: %s", why)
	}
	if why := staleKits(got, []string{"node"}, kitsDir); !strings.Contains(why, "lists the kits") {
		t.Errorf("a kit dropped from the flavor: %q", why)
	}
	writeKit(t, kitsDir, "gh", map[string]string{"isolagent.toml": "allow = [\"api.github.com\", \"uploads.github.com\"]\n"})
	if why := staleKits(got, []string{"node", "gh"}, kitsDir); !strings.Contains(why, "kit gh changed") {
		t.Errorf("an edited kit: %q", why)
	}

	// Rebuilt without kits: the record goes, so their rules don't linger.
	if err := writeKits(img, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := readKits(img); err != nil || got != nil {
		t.Errorf("after a build without kits: %+v, %v", got, err)
	}
	if err := writeKits(img, nil); err != nil {
		t.Errorf("no record to remove: %v", err)
	}
}

func TestSnapshotKitsRejects(t *testing.T) {
	kitsDir := t.TempDir()
	writeKit(t, kitsDir, "badrule", map[string]string{"isolagent.toml": "allow = [\"https://x\"]\n"})
	writeKit(t, kitsDir, "flavorkey", map[string]string{"isolagent.toml": "model_access = \"bedrock\"\n"})
	writeKit(t, kitsDir, "link", nil)
	testfs.Symlink(t, "/etc/passwd", filepath.Join(kitsDir, "link", "passwd"))
	for _, name := range []string{"missing", "badrule", "flavorkey", "link"} {
		if _, _, err := snapshotKits(kitsDir, []string{name}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "kit "+name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCheckKitKeys(t *testing.T) {
	kits, env := &config.Settings{Kits: []string{"node"}}, &config.Settings{Env: []string{"A=1"}}
	for _, c := range []struct {
		s      *config.Settings
		kitsOK bool
		want   string
	}{
		{nil, false, ""},
		{kits, true, ""},
		{kits, false, "kits belong in one of your flavors"},
		{env, true, "env belongs in a kit"},
		{env, false, "env belongs in a kit"},
	} {
		err := checkKitKeys("f.toml", c.s, c.kitsOK)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v kitsOK=%v: err = %v, want %q", c.s, c.kitsOK, err, c.want)
		}
	}
}
