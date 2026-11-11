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
		{Name: "claude-sandbox-repo", Running: true},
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
	es := []instance.Entry{{Name: "opencode-sandbox-repo", Running: true}, {Name: "claude-sandbox-other", Running: true}}
	e, err := resolveRunning(nil, both, repo, home, es)
	if err != nil || e.Name != "opencode-sandbox-repo" {
		t.Errorf("got %q, %v", e.Name, err)
	}
	if _, err := resolveRunning([]string{repo}, []flavor.Flavor{claudeFlavor}, home, home, es); err == nil ||
		!strings.Contains(err.Error(), "no sandbox claude-sandbox-repo running") {
		t.Errorf("narrowed to claude: %v", err)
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
