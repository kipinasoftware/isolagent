package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

func TestVMSize(t *testing.T) {
	both := &config.Settings{CPUs: 8, MemoryMiB: 16384}
	for _, tt := range []struct {
		name            string
		flavor          *config.Settings
		cpusSet, memSet bool
		cpus            uint
		mem             uint64
	}{
		{name: "config.toml's, with no flavor settings", cpus: 4, mem: 4096},
		{name: "config.toml's, with a flavor that says nothing", flavor: &config.Settings{}, cpus: 4, mem: 4096},
		{name: "the flavor's", flavor: both, cpus: 8, mem: 16384},
		{name: "the flavor's memory only", flavor: &config.Settings{MemoryMiB: 8192}, cpus: 4, mem: 8192},
		{name: "--mem wins, the flavor's cpus stay", flavor: both, memSet: true, cpus: 8, mem: 4096},
		{name: "--cpus wins, the flavor's memory stays", flavor: both, cpusSet: true, cpus: 4, mem: 16384},
		{name: "both flags win", flavor: both, cpusSet: true, memSet: true, cpus: 4, mem: 4096},
	} {
		// What the flags hold when they aren't given: config.toml's values.
		cpus, mem := uint(4), uint64(4096)
		o := sandboxOpts{cpus: &cpus, memMiB: &mem, cpusSet: tt.cpusSet, memSet: tt.memSet}
		if err := vmSize(&o, tt.flavor); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if cpus != tt.cpus || mem != tt.mem {
			t.Errorf("%s: %d vCPUs, %d MiB; want %d, %d", tt.name, cpus, mem, tt.cpus, tt.mem)
		}
	}
}

// --cpus and --mem get the limits a file's keys do.
func TestVMSizeChecksFlags(t *testing.T) {
	for _, tt := range []struct {
		cpus uint
		mem  uint64
	}{{0, 4096}, {65, 4096}, {4, 100}} {
		cpus, mem := tt.cpus, tt.mem
		o := sandboxOpts{cpus: &cpus, memMiB: &mem, cpusSet: true, memSet: true}
		if err := vmSize(&o, &config.Settings{CPUs: 8, MemoryMiB: 8192}); err == nil {
			t.Errorf("--cpus %d --mem %d accepted", tt.cpus, tt.mem)
		}
	}
}

func TestNoVMSizeInProjectFile(t *testing.T) {
	for _, s := range []*config.Settings{{MemoryMiB: 32768}, {CPUs: 16}} {
		if err := noVMSize(".isolagent.toml", s); err == nil || !strings.Contains(err.Error(), "belong in one of your flavors' isolagent.toml") {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, s := range []*config.Settings{nil, {Setup: []string{"npm ci"}}} {
		if err := noVMSize(".isolagent.toml", s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

// A project's own flavor can't size the VM either: the agent writes it too.
// Refused before anything is offered for approval.
func TestNoVMSizeInProjectFlavor(t *testing.T) {
	proj, instDir := t.TempDir(), t.TempDir()
	src := filepath.Join(proj, ".isolagent/claude-dev")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM debian\n"), 0o644)
	os.WriteFile(filepath.Join(src, config.FlavorFile), []byte("memory_mib = 60000\n"), 0o644)
	plan := &instance.Plan{Workdir: proj, Flavor: flavor.Flavor{Name: "claude-dev", Dir: src}}
	project := &config.Settings{Flavor: ".isolagent/claude-dev"}
	_, err := useProjectFlavor(plan, project, instDir, filepath.Join(t.TempDir(), "img.ext4"), approver{out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "cpus and memory_mib belong") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(instDir, "flavor.new")); !os.IsNotExist(err) {
		t.Errorf("the refused snapshot was left behind: %v", err)
	}
}

func TestNoOpenURLsInProjectFile(t *testing.T) {
	if err := noOpenURLs(".isolagent.toml", &config.Settings{OpenURLs: []string{"github.com"}}); err == nil || !strings.Contains(err.Error(), "belong") {
		t.Errorf("open_urls in a project file: %v", err)
	}
	for _, s := range []*config.Settings{nil, {Setup: []string{"npm ci"}}} {
		if err := noOpenURLs(".isolagent.toml", s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}
