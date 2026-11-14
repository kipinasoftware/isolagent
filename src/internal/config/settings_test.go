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
