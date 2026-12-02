package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

var claudeFlavor = flavor.Flavor{Name: "claude-sandbox", Agent: []string{"claude"}, Continue: []string{"--continue"}, Resume: "--resume"}

func TestAgentCmd(t *testing.T) {
	tests := []struct {
		cont    bool
		session string
		shell   bool
		want    []string
	}{
		{false, "", false, []string{"claude"}},
		{true, "", false, []string{"claude", "--continue"}},
		{false, "abc-123", false, []string{"claude", "--resume", "abc-123"}},
		{false, "", true, nil}, // the image's CMD: zsh
	}
	for _, tt := range tests {
		got, err := agentCmd(claudeFlavor, tt.cont, tt.session, tt.shell)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("agentCmd(c=%v, s=%q, shell=%v) = %q, %v; want %q", tt.cont, tt.session, tt.shell, got, err, tt.want)
		}
	}
	for _, bad := range []struct {
		cont    bool
		session string
		shell   bool
	}{{true, "x", false}, {true, "", true}, {false, "x", true}} {
		if _, err := agentCmd(claudeFlavor, bad.cont, bad.session, bad.shell); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if f := claudeFlavor; !slices.Equal(f.Agent, []string{"claude"}) {
		t.Error("agentCmd changed the flavor's Agent slice")
	}
}

func TestResolveRunning(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	other := filepath.Join(home, "other")
	os.MkdirAll(repo, 0o755)
	os.MkdirAll(other, 0o755)
	entries := []instance.Entry{
		{Name: "claude-sandbox-repo", Running: true, Info: instance.Info{Workdir: repo}},
		{Name: "claude-sandbox-old", Running: false},
	}
	pick := func(args []string, cwd string, es []instance.Entry) (string, error) {
		e, err := resolveRunning(args, []flavor.Flavor{claudeFlavor, {Name: "opencode-sandbox"}}, cwd, home, es)
		return e.Name, err
	}
	if n, err := pick(nil, repo, entries); n != "claude-sandbox-repo" || err != nil {
		t.Errorf("from its dir: %q %v", n, err)
	}
	if n, err := pick([]string{repo}, other, entries); n != "claude-sandbox-repo" || err != nil {
		t.Errorf("by dir: %q %v", n, err)
	}
	if n, err := pick([]string{"claude-sandbox-repo"}, other, entries); n != "claude-sandbox-repo" || err != nil {
		t.Errorf("by name: %q %v", n, err)
	}
	if n, err := pick(nil, other, entries); n != "claude-sandbox-repo" || err != nil {
		t.Errorf("the only running one: %q %v", n, err)
	}
	two := append(entries, instance.Entry{Name: "claude-sandbox-x", Running: true})
	if _, err := pick(nil, other, two); err == nil || !strings.Contains(err.Error(), "Running:\n  claude-sandbox-repo\n  claude-sandbox-x") {
		t.Errorf("two running, none for cwd: %v", err)
	}
	if _, err := pick([]string{"claude-sandbox-old"}, other, entries); err == nil || !strings.Contains(err.Error(), "no sandbox claude-sandbox-old running") {
		t.Errorf("stopped one: %v", err)
	}
	if _, err := pick(nil, other, nil); err == nil || strings.Contains(err.Error(), "Running") {
		t.Errorf("nothing running: %v", err)
	}
}

func TestPsTable(t *testing.T) {
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	psTable([]instance.Entry{
		{Name: "claude-sandbox-repo", Running: true, Info: instance.Info{Workdir: "/Users/me/repo", PID: 4242, Started: now.Add(-90 * time.Second)}},
		{Name: "claude-sandbox-old"},
	}, now, &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || strings.Join(strings.Fields(lines[1]), " ") != "claude-sandbox-repo /Users/me/repo 4242 1m30s" {
		t.Errorf("ps:\n%s", out.String())
	}
}

func TestConfirm(t *testing.T) {
	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "sure\n": false} {
		if got := confirm(strings.NewReader(answer), &bytes.Buffer{}, "? "); got != want {
			t.Errorf("answer %q: got %v", answer, got)
		}
	}
}

// A directory finds its sandbox whatever the flavor.
func TestResolveRunningAnyFlavor(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	os.MkdirAll(repo, 0o755)
	both := []flavor.Flavor{claudeFlavor, {Name: "opencode-sandbox"}}
	es := []instance.Entry{{Name: "opencode-sandbox-repo", Running: true, Info: instance.Info{Workdir: repo}}, {Name: "claude-sandbox-other", Running: true}}
	e, err := resolveRunning(nil, both, repo, home, es)
	if err != nil || e.Name != "opencode-sandbox-repo" {
		t.Errorf("got %q, %v", e.Name, err)
	}
	if _, err := resolveRunning([]string{repo}, []flavor.Flavor{claudeFlavor}, home, home, es); err == nil ||
		!strings.Contains(err.Error(), "no sandbox claude-sandbox-repo running") {
		t.Errorf("narrowed to claude: %v", err)
	}
	// Nor is a sandbox started with --name for the folder found under another flavor.
	named := instance.Entry{Name: "mine", Running: true, Info: instance.Info{Workdir: instance.Workdir(repo, home), Flavor: "opencode-sandbox"}}
	if _, err := resolveRunning([]string{repo}, []flavor.Flavor{claudeFlavor}, home, home, []instance.Entry{named}); err == nil {
		t.Error("--flavor claude-sandbox found the opencode sandbox by its folder")
	}
	if e, err := resolveRunning([]string{repo}, both, home, home, []instance.Entry{named}); err != nil || e.Name != "mine" {
		t.Errorf("any flavor: got %q, %v", e.Name, err)
	}
}

func TestFlavorsForProjectFlavor(t *testing.T) {
	home := t.TempDir()
	cfg := cfgFor(home)
	os.MkdirAll(filepath.Join(cfg.FlavorsDir, "claude-sandbox"), 0o755)
	proj := filepath.Join(home, "proj")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, config.ProjectFile), []byte("flavor = \".isolagent/claude-dev\"\n"), 0o644)
	names := func(name string) (out []string) {
		fs, err := flavorsFor(name, []string{proj}, home, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			out = append(out, f.Name)
		}
		return out
	}
	// exec, down and egress-log find a project's sandbox by its folder.
	if got := names(""); !slices.Equal(got, []string{"claude-sandbox", "claude-dev"}) {
		t.Errorf("every flavor: %q", got)
	}
	if got := names("claude-sandbox"); !slices.Equal(got, []string{"claude-sandbox"}) {
		t.Errorf("--flavor: %q", got)
	}
}

func TestCleanPlan(t *testing.T) {
	home, configDir, images := t.TempDir(), t.TempDir(), t.TempDir()
	cfg := cfgFor(home)
	proj := filepath.Join(home, "proj")
	os.MkdirAll(proj, 0o755)
	state := filepath.Join(configDir, "isolagent", "state", "claude-sandbox")
	os.MkdirAll(state, 0o700)
	os.WriteFile(filepath.Join(images, "claude-sandbox"+diskExt), nil, 0o644)
	plan := func(flavorName, dir string, entries []instance.Entry) ([]string, string, error) {
		return cleanPlan(flavorName, dir, home, configDir, images, cfg, entries)
	}

	// No project flavor: claude-sandbox's image and state.
	got, note, err := plan("", proj, nil)
	if err != nil || note != "" || !slices.Equal(got, []string{filepath.Join(images, "claude-sandbox"+diskExt), state}) {
		t.Errorf("default: %q %q %v", got, note, err)
	}

	// A project flavor: its image and digest only, never the shared state.
	os.WriteFile(filepath.Join(proj, config.ProjectFile), []byte("flavor = \".isolagent/claude-node\"\n"), 0o644)
	_, img, _ := projectFlavor([]string{proj}, home, cfg)
	img = filepath.Join(images, filepath.Base(img))
	os.WriteFile(img, nil, 0o644)
	os.WriteFile(img+".flavor", []byte("d\n"), 0o644)
	got, note, err = plan("", proj, nil)
	if err != nil || !slices.Equal(got, []string{img, img + ".flavor"}) || !strings.Contains(note, "claude-sandbox") {
		t.Errorf("project flavor: %q %q %v", got, note, err)
	}
	// --flavor still means one of yours, state included.
	if got, _, _ := plan("claude-sandbox", proj, nil); !slices.Equal(got, []string{filepath.Join(images, "claude-sandbox"+diskExt), state}) {
		t.Errorf("--flavor: %q", got)
	}

	// Only what exists: after deleting, nothing.
	os.Remove(img)
	os.Remove(img + ".flavor")
	if got, _, err := plan("", proj, nil); err != nil || len(got) != 0 {
		t.Errorf("deleted already: %q %v", got, err)
	}

	// Not while its sandbox runs; another project's claude-node is fine.
	running := []instance.Entry{{Name: "claude-node-proj", Running: true, Info: instance.Info{Flavor: "claude-node"}}}
	if _, _, err := plan("", proj, running); err == nil || !strings.Contains(err.Error(), "claude-node-proj is running") {
		t.Errorf("running: %v", err)
	}
	other := []instance.Entry{{Name: "claude-node-other", Running: true, Info: instance.Info{Flavor: "claude-node"}}}
	if _, _, err := plan("", proj, other); err != nil {
		t.Errorf("another project's sandbox: %v", err)
	}
}

// #25: two folders with the same name get the same instance name, and a
// project file can pick a flavor that makes another project's. A folder's
// commands mustn't act on the other folder's sandbox.
func TestResolveRunningNameCollision(t *testing.T) {
	home := t.TempDir()
	a, b := filepath.Join(home, "a", "app"), filepath.Join(home, "b", "app")
	os.MkdirAll(a, 0o755)
	os.MkdirAll(b, 0o755)
	es := []instance.Entry{{Name: "claude-sandbox-app", Running: true, Info: instance.Info{Workdir: a, Flavor: "claude-sandbox"}}}
	flavors := []flavor.Flavor{claudeFlavor}
	for _, c := range []struct {
		args []string
		cwd  string
	}{{nil, b}, {[]string{b}, home}} {
		if e, err := resolveRunning(c.args, flavors, c.cwd, home, es); err == nil || !strings.Contains(err.Error(), "is running for "+a) {
			t.Errorf("args %q cwd %s: got %q, %v; want it refused", c.args, c.cwd, e.Name, err)
		}
	}
	// Its own folder, and its name, still find it.
	if e, err := resolveRunning(nil, flavors, a, home, es); err != nil || e.Name != "claude-sandbox-app" {
		t.Errorf("from its own folder: %q, %v", e.Name, err)
	}
	if e, err := resolveRunning([]string{"claude-sandbox-app"}, flavors, b, home, es); err != nil || e.Name != "claude-sandbox-app" {
		t.Errorf("by name: %q, %v", e.Name, err)
	}
}
