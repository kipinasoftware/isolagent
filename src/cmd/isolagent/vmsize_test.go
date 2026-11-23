package main

import (
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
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
		vmSize(&o, tt.flavor)
		if cpus != tt.cpus || mem != tt.mem {
			t.Errorf("%s: %d vCPUs, %d MiB; want %d, %d", tt.name, cpus, mem, tt.cpus, tt.mem)
		}
	}
}

func TestNoVMSizeInProjectFile(t *testing.T) {
	for _, s := range []*config.Settings{{MemoryMiB: 32768}, {CPUs: 16}} {
		if err := noVMSize(s); err == nil || !strings.Contains(err.Error(), "belong in the flavor's isolagent.toml") {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, s := range []*config.Settings{nil, {Setup: []string{"npm ci"}}} {
		if err := noVMSize(s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}
