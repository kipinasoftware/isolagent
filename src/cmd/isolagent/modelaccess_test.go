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
