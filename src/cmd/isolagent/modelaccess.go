package main

import (
	"fmt"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// modelAccess decides how a sandbox reaches its model: the project's
// model_access, else the flavor's, else config.toml's default. It returns
// the config to use for this sandbox, which keeps only that provider, the
// choice, and which file made it ("" for the default). The project's file
// counts only once approved; the choice can only name a provider config.toml
// configures, so a project can't route the user's credentials anywhere new.
// With Bedrock, the flavor's and then the project's [bedrock.models] pick the
// models; the region and key are config.toml's alone.
func modelAccess(cfg *config.Config, flavorSettings, project *config.Settings) (*config.Config, string, string, error) {
	choice, from := cfg.DefaultModelAccess(), ""
	if flavorSettings != nil && flavorSettings.ModelAccess != "" {
		choice, from = flavorSettings.ModelAccess, "the flavor's "+config.FlavorFile
	}
	if project != nil && project.ModelAccess != "" {
		choice, from = project.ModelAccess, config.ProjectFile
	}
	eff, err := cfg.WithModelAccess(choice)
	if err != nil {
		if from != "" {
			err = fmt.Errorf("%s: %w", from, err)
		}
		return nil, "", "", err
	}
	// [bedrock.models] from the flavor, then the project, over config.toml's;
	// a copy, so cfg's table stays as it is for other sandboxes.
	if eff.Bedrock != nil {
		b := *eff.Bedrock
		for _, s := range []*config.Settings{flavorSettings, project} {
			if s != nil && s.Bedrock != nil {
				b.Models = b.Models.Over(s.Bedrock.Models)
			}
		}
		eff.Bedrock = &b
	}
	return eff, choice, from, nil
}
