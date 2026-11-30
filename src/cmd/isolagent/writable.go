package main

import (
	"fmt"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// checkWritable refuses a start whose sandbox could write the files that
// decide what it may do: the config, whose [secrets] commands run on this
// machine, and, for a flavor from flavors_dir, the flavor folder (its allow
// list is re-read on every request) and its kits. A project's own flavor is
// used from an approved copy, so its folder in the project is fine.
func checkWritable(plan *instance.Plan, configPath string, fromFlavorsDir bool) error {
	if share := plan.WritableShare(configPath); share != "" {
		return fmt.Errorf("the config %s is inside %s, which this sandbox can write: the agent could change it, "+
			"and isolagent runs its [secrets] commands on this machine. Keep the config outside the folders you run sandboxes on",
			configPath, share)
	}
	if !fromFlavorsDir {
		return nil
	}
	f := plan.Flavor
	for _, p := range []string{f.Dir, f.Settings, config.KitsDir(f.Dir)} {
		if share := plan.WritableShare(p); share != "" {
			return fmt.Errorf("the flavor %s (%s) is inside %s, which this sandbox can write: the agent could widen its own allow list. "+
				"Keep flavors_dir outside the folders you run sandboxes on, or make it this project's own flavor "+
				"(flavor = \"<folder>\" in %s), which is used from an approved copy", f.Name, p, share, config.ProjectFile)
		}
	}
	return nil
}
