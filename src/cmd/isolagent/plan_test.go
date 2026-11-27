package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentconfig "github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

func cfgFor(home string) *agentconfig.Config {
	return &agentconfig.Config{FlavorsDir: home, HostClaudeDir: filepath.Join(home, ".claude"), P10kFile: filepath.Join(home, ".p10k.zsh"), CPUs: 4, MemoryMiB: 4096}
}

func TestPlanFor(t *testing.T) {
	home, config := t.TempDir(), t.TempDir()
	project := filepath.Join(home, "project")
	os.MkdirAll(project, 0o755)

	if p, err := planFor("", nil, nil, home, config, cfgFor(home), instance.Options{}); p != nil || err != nil {
		t.Errorf("no image: got %v, %v; want nothing shared", p, err)
	}
	p, err := planFor("images/claude-sandbox.ext4", []string{project}, nil, home, config, cfgFor(home), instance.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Workdir != project || p.Shares[len(p.Shares)-1].Host != filepath.Join(config, "isolagent/state/claude-sandbox") {
		t.Errorf("plan %+v", p)
	}

	tests := []struct {
		name, image string
		args        []string
		want        string
	}{
		{"directory without image", "", []string{project}, "needs -image"},
		{"two directories", "images/claude-sandbox.ext4", []string{project, project}, "one project directory"},
		{"unknown flavor", "images/other.ext4", nil, "must start with an agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := planFor(tt.image, tt.args, nil, home, config, cfgFor(home), instance.Options{}); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}
