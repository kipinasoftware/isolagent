package main

import (
	"fmt"
	"log"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// noVMSize refuses a project's file that sets the VM's size: the agent writes
// that file, and one yes to its other keys shouldn't hand it the host's
// memory. Said before the file is offered for approval.
func noVMSize(project *config.Settings) error {
	if project != nil && (project.CPUs != 0 || project.MemoryMiB != 0) {
		return fmt.Errorf("%s: cpus and memory_mib belong in the flavor's %s, or in --cpus and --mem", config.ProjectFile, config.FlavorFile)
	}
	return nil
}

// vmSize settles the VM's vCPUs and memory in o: --cpus and --mem when given,
// else the flavor's settings, else config.toml's (the flags' defaults).
func vmSize(o *sandboxOpts, flavorSettings *config.Settings) {
	if flavorSettings == nil {
		return
	}
	from := false
	if c := flavorSettings.CPUs; c != 0 && !o.cpusSet {
		*o.cpus, from = c, true
	}
	if m := flavorSettings.MemoryMiB; m != 0 && !o.memSet {
		*o.memMiB, from = m, true
	}
	if from {
		log.Printf("VM size: %d vCPUs, %d MiB (from the flavor's %s)", *o.cpus, *o.memMiB, config.FlavorFile)
	}
}
