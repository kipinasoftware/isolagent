package main

import (
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
)

func TestModelAccessChoice(t *testing.T) {
	cfg := &config.Config{ModelAccess: config.Subscription, Bedrock: &config.Bedrock{Region: "eu-north-1"}}
	bedrock := &config.Settings{ModelAccess: config.UseBedrock}
	sub := &config.Settings{ModelAccess: config.Subscription}
	vertex := &config.Settings{ModelAccess: config.UseVertex}
	for _, tt := range []struct {
		name            string
		flavor, project *config.Settings
		want, from, err string
	}{
		{"config default", nil, nil, config.Subscription, "", ""},
		{"project picks bedrock", nil, bedrock, config.UseBedrock, config.ProjectFile, ""},
		{"flavor picks bedrock", bedrock, nil, config.UseBedrock, "the flavor's " + config.FlavorFile, ""},
		{"project wins over flavor", bedrock, sub, config.Subscription, config.ProjectFile, ""},
		{"not configured", nil, vertex, "", "", config.ProjectFile + ": model_access = \"vertex\", but config.toml has no [vertex]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			eff, choice, from, err := modelAccess(cfg, tt.flavor, tt.project)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("got %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || choice != tt.want || from != tt.from || (eff.Bedrock != nil) != (tt.want == config.UseBedrock) {
				t.Errorf("got %q from %q (bedrock %v), %v", choice, from, eff.Bedrock != nil, err)
			}
		})
	}
}

func TestModelAccessBedrockModels(t *testing.T) {
	cfg := &config.Config{Bedrock: &config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Opus: "cfg-opus", Haiku: "cfg-haiku"}}}
	flavor := &config.Settings{Bedrock: &config.SettingsBedrock{Models: config.BedrockModels{Opus: "flavor-opus", Start: "opus"}}}
	project := &config.Settings{Bedrock: &config.SettingsBedrock{Models: config.BedrockModels{Opus: "project-opus"}}}
	eff, _, _, err := modelAccess(cfg, flavor, project)
	if err != nil {
		t.Fatal(err)
	}
	want := config.BedrockModels{Start: "opus", Opus: "project-opus", Haiku: "cfg-haiku"}
	if eff.Bedrock.Models != want || eff.Bedrock.Region != "eu-north-1" {
		t.Errorf("got %+v, want %+v", eff.Bedrock, want)
	}
	if cfg.Bedrock.Models.Opus != "cfg-opus" {
		t.Errorf("config.toml's table changed: %+v", cfg.Bedrock.Models)
	}
	// Without Bedrock the models are ignored.
	eff, _, _, err = modelAccess(cfg, nil, &config.Settings{ModelAccess: config.Subscription, Bedrock: project.Bedrock})
	if err != nil || eff.Bedrock != nil {
		t.Errorf("subscription: %+v, %v", eff.Bedrock, err)
	}
}
