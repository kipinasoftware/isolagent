package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	tests := []struct {
		name, body string
		wantErr    string // empty: loads
	}{
		{"full", "allow = [\"example.com\", \".npmjs.org\"]\ntunnel_ports = [5432]\nsetup = [\"npm ci\"]\n", ""},
		{"empty", "", ""},
		{"typo", "alow = [\"example.com\"]\n", "unknown keys: alow"},
		{"isolagent's own port", "tunnel_ports = [3128]\n", "3128 isn't usable"},
		{"the container proxy port", "tunnel_ports = [3129]\n", "3129 isn't usable"},
		{"not toml", "allow = example.com\n", ProjectFile},
		{"vm size", "cpus = 8\nmemory_mib = 16384\n", ""},
		{"memory only", "memory_mib = 8192\n", ""},
		{"no cpus", "cpus = 0\n", "cpus = 0: at least 1"},
		{"too many cpus", "cpus = 65\n", "cpus = 65: too many"},
		{"too little memory", "memory_mib = 256\n", "memory_mib = 256: at least 512"},
		{"no memory", "memory_mib = 0\n", "memory_mib = 0: at least 512"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ProjectFile), []byte(tt.body), 0o644); err != nil {
				t.Fatal(err)
			}
			p, err := LoadSettings(filepath.Join(dir, ProjectFile))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("got %v, want an error with %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(p.Raw) != tt.body {
				t.Errorf("raw %q", p.Raw)
			}
			if tt.name == "vm size" && (p.CPUs != 8 || p.MemoryMiB != 16384) || tt.name == "memory only" && (p.CPUs != 0 || p.MemoryMiB != 8192) {
				t.Errorf("got %d vCPUs, %d MiB", p.CPUs, p.MemoryMiB)
			}
			if tt.name == "full" && (!slices.Equal(p.Allow, []string{"example.com", ".npmjs.org"}) || !slices.Equal(p.TunnelPorts, []int{5432}) || !slices.Equal(p.Setup, []string{"npm ci"})) {
				t.Errorf("got %+v", p)
			}
		})
	}
}

func TestLoadSettingsMissing(t *testing.T) {
	if p, err := LoadSettings(filepath.Join(t.TempDir(), FlavorFile)); p != nil || err != nil {
		t.Errorf("got %+v, %v", p, err)
	}
}

func TestAllowRules(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FlavorFile)
	if _, err := AllowRules(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: %v, want fs.ErrNotExist", err)
	}
	os.WriteFile(path, []byte("allow = [\"claude.ai\", \"!evil.example.com\"]\ntunnel_ports = [5432]\n"), 0o644)
	if rules, err := AllowRules(path); err != nil || len(rules) != 2 || rules[1] != "!evil.example.com" {
		t.Errorf("got %q, %v", rules, err)
	}
	os.WriteFile(path, []byte("allow = [\"claude.ai\"]\nalow = []\n"), 0o644)
	if _, err := AllowRules(path); err == nil || !strings.Contains(err.Error(), "alow") {
		t.Errorf("a typo in a key was accepted: %v", err)
	}
}

func TestSettingsModelAccess(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) (*Settings, error) {
		p := filepath.Join(dir, ProjectFile)
		os.WriteFile(p, []byte(body), 0o644)
		return LoadSettings(p)
	}
	s, err := write("model_access = \"bedrock\"\n")
	if err != nil || s.ModelAccess != UseBedrock {
		t.Errorf("got %+v, %v", s, err)
	}
	if _, err := write("model_access = \"openai\"\n"); err == nil || !strings.Contains(err.Error(), "use subscription, bedrock or vertex") {
		t.Errorf("unknown value: %v", err)
	}
}

func TestSettingsKitsAndEnv(t *testing.T) {
	for body, wantErr := range map[string]string{
		`kits = ["node", "gh-cli"]`: "",
		`env = ["NODE_OPTIONS=--max-old-space-size=4096", "npm_config_fund=false"]`: "",
		`kits = ["Node"]`:         `"Node": use lowercase`,
		`kits = ["node", "node"]`: "listed twice",
		`kits = ["../x"]`:         "use lowercase",
		`env = ["NO_EQUALS"]`:     "use NAME=value",
		`env = ["1BAD=x"]`:        "use NAME=value",
	} {
		_, err := ParseSettings("f.toml", []byte(body))
		if (err == nil) != (wantErr == "") || err != nil && !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%s: err = %v, want %q", body, err, wantErr)
		}
	}
}

func TestLoadKit(t *testing.T) {
	dir := t.TempDir()
	if s, err := LoadKit(dir); err != nil || s == nil || len(s.Allow) > 0 {
		t.Errorf("a kit without a file: %+v, %v", s, err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, FlavorFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("allow = [\"nodejs.org\"]\ntunnel_ports = [9229]\nsetup = [\"npm -v\"]\nenv = [\"A=1\"]\n")
	if s, err := LoadKit(dir); err != nil || !slices.Equal(s.Allow, []string{"nodejs.org"}) || !slices.Equal(s.Env, []string{"A=1"}) {
		t.Errorf("kit file: %+v, %v", s, err)
	}
	for _, body := range []string{`kits = ["gh"]`, `flavor = "x"`, `model_access = "bedrock"`, `read_only = ["~/x"]`, `cpus = 2`, `memory_mib = 1024`, "[bedrock.models]\nopus = \"x\""} {
		write(body)
		if _, err := LoadKit(dir); err == nil || !strings.Contains(err.Error(), "a kit's file has only") {
			t.Errorf("%s in a kit's file: err = %v", body, err)
		}
	}
}

func TestSettingsBedrockModels(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) (*Settings, error) {
		p := filepath.Join(dir, ProjectFile)
		os.WriteFile(p, []byte(body), 0o644)
		return LoadSettings(p)
	}
	s, err := write("[bedrock.models]\nstart = \"opus\"\nopus = \"eu.anthropic.claude-opus-5\"\n")
	if err != nil || s.Bedrock == nil || s.Bedrock.Models.Opus != "eu.anthropic.claude-opus-5" || s.Bedrock.Models.Start != "opus" {
		t.Errorf("got %+v, %v", s, err)
	}
	// The region and key are config.toml's alone.
	if _, err := write("[bedrock]\nregion = \"us-east-1\"\n"); err == nil || !strings.Contains(err.Error(), "unknown keys: bedrock.region") {
		t.Errorf("region in a project file: %v", err)
	}
	if _, err := write("[bedrock.models]\nopus = \"a b\"\n"); err == nil || !strings.Contains(err.Error(), "no spaces") {
		t.Errorf("bad id: %v", err)
	}
}

func TestAgentKey(t *testing.T) {
	// In a flavor's file: the name of an agent kit.
	s, err := ParseSettings("f", []byte("kits = [\"codex\"]\nagent = \"codex\"\n"))
	if err != nil || s.AgentKit != "codex" || s.KitAgent != nil {
		t.Errorf("agent = \"codex\": %+v, %v", s, err)
	}
	// In a kit's file: the [agent] table.
	s, err = ParseSettings("k", []byte("state = \".codex\"\nstate_per_sandbox = true\n[agent]\ncommand = [\"codex\"]\ncontinue = [\"resume\", \"--last\"]\nresume = \"resume\"\n"))
	if err != nil || s.AgentKit != "" || s.KitAgent == nil || s.KitAgent.Resume != "resume" || len(s.KitAgent.Continue) != 2 || s.State != ".codex" || !s.StatePerSandbox {
		t.Errorf("[agent]: %+v %+v, %v", s, s.KitAgent, err)
	}
	for body, want := range map[string]string{
		"agent = \"Codex!\"\n":                "name one of the flavor's kits",
		"agent = 3\n":                         "an [agent] table",
		"[agent]\nresume = \"r\"\n":           "command names the program",
		"[agent]\ncommand = [\"c\"]\nx = 1\n": "unknown keys: agent.x",
		"state = \"../outside\"\n":            "inside the home folder",
		"state = \"/abs\"\n":                  "inside the home folder",
		"state = \".\"\n":                     "inside the home folder",
	} {
		if _, err := ParseSettings("f", []byte(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", body, err, want)
		}
	}
}

func TestLoadKitAgentAndState(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) { os.WriteFile(filepath.Join(dir, FlavorFile), []byte(body), 0o644) }
	write("state = \".codex\"\n[agent]\ncommand = [\"codex\"]\n")
	if s, err := LoadKit(dir); err != nil || s.KitAgent == nil || s.State != ".codex" {
		t.Errorf("agent kit: %+v, %v", s, err)
	}
	write("agent = \"codex\"\n")
	if _, err := LoadKit(dir); err == nil || !strings.Contains(err.Error(), "a kit's file has only") {
		t.Errorf("agent = in a kit: %v", err)
	}
	write("state_per_sandbox = true\n")
	if _, err := LoadKit(dir); err == nil || !strings.Contains(err.Error(), "needs a state folder") {
		t.Errorf("state_per_sandbox alone: %v", err)
	}
}
