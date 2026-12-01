package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
)

func TestInitHost(t *testing.T) {
	home := t.TempDir()
	examples := "../../../examples"
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	if err := initHost(home, "~/flavors", examples, devnull); err != nil {
		t.Fatal(err)
	}
	// The written config loads, with only flavors_dir set and every default in place.
	c, err := config.Load(config.Path(home), home)
	if err != nil {
		t.Fatal(err)
	}
	if c.FlavorsDir != filepath.Join(home, "flavors") || c.Vertex != nil || c.AWS != nil || c.Bedrock != nil || c.CPUs != 4 {
		t.Errorf("config from the template: %+v", c)
	}
	// Every documented key appears in the template, commented, so the file is the reference.
	raw, _ := os.ReadFile(config.Path(home))
	for _, key := range []string{"host_claude_dir", "p10k_file", "cpus", "memory_mib", "tunnel_ports", "[vertex]", "project_id", "[aws]", "role_name", "accounts", "[bedrock]", "[bedrock.models]", "start", "opencode"} {
		if !strings.Contains(string(raw), "# "+key) && !strings.Contains(string(raw), "# "+key+" ") {
			t.Errorf("template lacks a commented %s", key)
		}
	}
	// The example flavors are copied, with the executable bit kept.
	for _, flavor := range []string{"claude-sandbox", "opencode-sandbox", "cursor-sandbox"} {
		for _, f := range []string{"Dockerfile", "entrypoint.sh", "isolagent.toml"} {
			if _, err := os.Stat(filepath.Join(home, "flavors", flavor, f)); err != nil {
				t.Errorf("%s/%s: %v", flavor, f, err)
			}
		}
		if info, err := os.Stat(filepath.Join(home, "flavors", flavor, "entrypoint.sh")); err == nil && info.Mode()&0o100 == 0 {
			t.Errorf("%s/entrypoint.sh isn't executable", flavor)
		}
		if _, err := config.LoadSettings(filepath.Join(home, "flavors", flavor, config.FlavorFile)); err != nil {
			t.Errorf("%s/isolagent.toml: %v", flavor, err)
		}
	}
	// A second run changes nothing.
	os.WriteFile(config.Path(home), []byte("flavors_dir = \"~/mine\"\n"), 0o644)
	if err := initHost(home, "~/flavors", examples, devnull); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(config.Path(home)); string(raw) != "flavors_dir = \"~/mine\"\n" {
		t.Error("init overwrote an existing config")
	}
}

func TestInitProject(t *testing.T) {
	dir := t.TempDir()
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	if err := initProject(dir, devnull); err != nil {
		t.Fatal(err)
	}
	s, err := config.LoadSettings(filepath.Join(dir, config.ProjectFile))
	if err != nil || s == nil || len(s.Allow) != 0 || len(s.Setup) != 0 {
		t.Errorf("template settings: %+v, %v", s, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, config.ProjectFile))
	for _, key := range []string{"# allow", "# tunnel_ports", "# setup"} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("template lacks %s", key)
		}
	}
}

// --flavors-dir follows config.toml's path rule, checked before anything is written.
func TestInitHostFlavorsDir(t *testing.T) {
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	examples := "../../../examples"

	home := t.TempDir()
	err := initHost(home, "flavors", examples, devnull)
	if err == nil || !strings.Contains(err.Error(), `--flavors-dir "flavors": use an absolute path`) {
		t.Errorf("relative --flavors-dir: got %v", err)
	}
	if _, err := os.Stat(config.Path(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("config.toml written despite the bad --flavors-dir: %v", err)
	}
	if _, err := os.Stat("flavors"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("flavors copied relative to the current directory")
	}

	accepted := func(name, arg, home, want string) {
		t.Helper()
		if err := initHost(home, arg, examples, devnull); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(want, "claude-sandbox", "Dockerfile")); err != nil {
			t.Errorf("%s: flavors not copied to %s: %v", name, want, err)
		}
		if c, err := config.Load(config.Path(home), home); err != nil || c.FlavorsDir != want {
			t.Errorf("%s: config.toml loads as %v, %v; want flavors_dir %s", name, c, err, want)
		}
	}
	home = t.TempDir()
	accepted("~", "~", home, home)
	abs := filepath.Join(t.TempDir(), "elsewhere", "flavors")
	accepted("an absolute path", abs, t.TempDir(), abs)
}

// --project writes only into a directory that exists.
func TestInitProjectNeedsADirectory(t *testing.T) {
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	base := t.TempDir()

	missing := filepath.Join(base, "typo")
	if err := initProject(missing, devnull); err == nil || !strings.Contains(err.Error(), "no such directory") {
		t.Errorf("missing dir: got %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Error("init --project created the mistyped directory")
	}

	file := filepath.Join(base, "a-file")
	os.WriteFile(file, nil, 0o644)
	if err := initProject(file, devnull); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a file: got %v", err)
	}
}

// A .isolagent.toml the agent left as a symlink, even a dangling one, is
// left alone: following it would create the link's target outside the project.
func TestInitProjectPlantedSymlink(t *testing.T) {
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "planted")
	if err := os.Symlink(target, filepath.Join(dir, config.ProjectFile)); err != nil {
		t.Fatal(err)
	}
	if err := initProject(dir, devnull); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("wrote through the symlink to %s: %v", target, err)
	}
}

// #44: with ISOLAGENT_CONFIG, init writes that file, its flavors go next to
// it, and the data folder is the config's own.
func TestInitSeparateConfig(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	cfg := filepath.Join(dir, "isolagent.toml")
	t.Setenv("ISOLAGENT_CONFIG", cfg)
	examples := t.TempDir()
	os.MkdirAll(filepath.Join(examples, "claude-sandbox"), 0o755)
	os.WriteFile(filepath.Join(examples, "claude-sandbox", "Dockerfile"), []byte("FROM x\n"), 0o644)
	out, _ := os.CreateTemp(t.TempDir(), "out")
	defer out.Close()
	if err := initHost(home, "flavors", examples, out); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(cfg, home)
	if err != nil || c.FlavorsDir != filepath.Join(dir, "flavors") {
		t.Fatalf("config %+v, %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "flavors", "claude-sandbox", "Dockerfile")); err != nil {
		t.Errorf("flavors not next to the config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "isolagent", "config.toml")); err == nil {
		t.Error("wrote your own config.toml too")
	}
	root, err := dataRoot()
	if own, _ := os.UserConfigDir(); err != nil || root != filepath.Join(own, "isolagent", "configs", config.Namespace()) {
		t.Errorf("data root %s, %v", root, err)
	}
}

func TestInitHostKitsOneByOne(t *testing.T) {
	home := t.TempDir()
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	if err := initHost(home, "~/flavors", "../../../examples", devnull); err != nil {
		t.Fatal(err)
	}
	flavors := filepath.Join(home, "flavors")
	for _, f := range []string{"kits/node/Dockerfile", "kits/claude/start.sh", "kits/codex/isolagent.toml", "multi-sandbox/isolagent.toml"} {
		if _, err := os.Stat(filepath.Join(flavors, f)); err != nil {
			t.Errorf("example %s: %v", f, err)
		}
	}
	// A kit of your own, and an edited example kit: a later init adds only what's missing.
	os.WriteFile(filepath.Join(flavors, "kits/node/Dockerfile"), []byte("MINE\n"), 0o644)
	os.RemoveAll(filepath.Join(flavors, "kits/gh"))
	os.MkdirAll(filepath.Join(flavors, "kits/mine"), 0o755)
	os.Remove(config.Path(home)) // init refuses to overwrite the config, not the flavors
	if err := initHost(home, "~/flavors", "../../../examples", devnull); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(flavors, "kits/node/Dockerfile")); string(b) != "MINE\n" {
		t.Errorf("an existing kit was overwritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(flavors, "kits/gh/Dockerfile")); err != nil {
		t.Errorf("a missing example kit wasn't added: %v", err)
	}
	if _, err := os.Stat(filepath.Join(flavors, "kits/mine")); err != nil {
		t.Errorf("your own kit: %v", err)
	}
}
