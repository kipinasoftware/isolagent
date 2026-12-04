package main

import (
	"fmt"
	"log"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// noVMSize refuses a file from the project that sets the VM's size: its
// .isolagent.toml, or its own flavor's isolagent.toml. The agent writes both,
// and one yes to their other keys shouldn't hand it the host's memory. Said
// before the file is offered for approval.
func noVMSize(file string, s *config.Settings) error {
	if s != nil && (s.CPUs != 0 || s.MemoryMiB != 0) {
		return fmt.Errorf("%s: cpus and memory_mib belong in one of your flavors' %s, or in --cpus and --mem, not in the project, which the agent can write", file, config.FlavorFile)
	}
	return nil
}

// noOpenURLs refuses open_urls in a file from the project (see noVMSize): a link
// opens in the browser the user is logged in to, so which hosts may is the
// user's choice, in one of their flavors.
func noOpenURLs(file string, s *config.Settings) error {
	if s != nil && len(s.OpenURLs) > 0 {
		return fmt.Errorf("%s: open_urls belongs in one of your flavors' %s, not in the project, which the agent can write", file, config.FlavorFile)
	}
	return nil
}

// vmSize settles the VM's vCPUs and memory in o: --cpus and --mem when given,
// else the flavor's settings, else config.toml's (the flags' defaults), and
// checks the result.
func vmSize(o *sandboxOpts, flavorSettings *config.Settings) error {
	cpusFrom, memFrom := "config.toml", "config.toml"
	if o.cpusSet {
		cpusFrom = "--cpus"
	} else if flavorSettings != nil && flavorSettings.CPUs != 0 {
		*o.cpus, cpusFrom = flavorSettings.CPUs, "the flavor"
	}
	if o.memSet {
		memFrom = "--mem"
	} else if flavorSettings != nil && flavorSettings.MemoryMiB != 0 {
		*o.memMiB, memFrom = flavorSettings.MemoryMiB, "the flavor"
	}
	if err := config.CheckVMSize(*o.cpus, *o.memMiB); err != nil {
		return fmt.Errorf("VM size: %w", err)
	}
	if cpusFrom == "the flavor" || memFrom == "the flavor" {
		log.Printf("VM size: %d vCPUs (%s), %d MiB (%s)", *o.cpus, cpusFrom, *o.memMiB, memFrom)
	}
	return nil
}
