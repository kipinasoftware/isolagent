package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
)

func TestBedrockWiring(t *testing.T) {
	hosts := []string{"bedrock.eu-north-1.amazonaws.com", "bedrock-runtime.eu-north-1.amazonaws.com"}
	withKey := func(k string) string {
		if k == "AWS_BEARER_TOKEN_BEDROCK" {
			return "ABSKreal"
		}
		return ""
	}
	tests := []struct {
		name    string
		bedrock *config.Bedrock
		getenv  func(string) string
		rules   []string
		env     bool // the key is in the env for the guest (before Placeholders)
		note    bool // a note instead
	}{
		{"no [bedrock]: the key isn't read even when set", nil, withKey, nil, false, false},
		{"role mode: rules, the key isn't read", &config.Bedrock{Region: "eu-north-1", Account: "prod"}, withKey, hosts, false, false},
		{"API-key mode", &config.Bedrock{Region: "eu-north-1"}, withKey, hosts, true, false},
		{"API-key mode, no key", &config.Bedrock{Region: "eu-north-1"}, func(string) string { return "" }, hosts, false, true},
	}
	// No commands run on the host here: the keychain answers nothing.
	noKeychain := func(string, ...string) (string, error) { return "", nil }
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bedrockRules(tt.bedrock); !slices.Equal(got, tt.rules) {
				t.Errorf("rules %q, want %q", got, tt.rules)
			}
			r, extra := bedrockKey(tt.bedrock, noKeychain, tt.getenv, creds.Sources{})
			if got := slices.Equal(r.Env, []string{"AWS_BEARER_TOKEN_BEDROCK=ABSKreal"}); got != tt.env {
				t.Errorf("env %q, want the key: %v", r.Env, tt.env)
			}
			if (len(r.Notes) == 1) != tt.note {
				t.Errorf("notes %q, want a note: %v", r.Notes, tt.note)
			}
			if (len(extra) == 1) != tt.env {
				t.Errorf("credentials %v: the key and its credential must come together", extra)
			}

			// What prepare does next: the guest never sees the key itself.
			guest, inj := creds.Placeholders(append([]string{"GIT_AUTHOR_NAME=x"}, r.Env...), extra...)
			if strings.Contains(strings.Join(guest, " "), "ABSKreal") {
				t.Errorf("the real key reaches the guest: %q", guest)
			}
			for _, h := range tt.rules {
				if tt.env && !inj.Applies(h) {
					t.Errorf("an allowed Bedrock host gets no key: %s", h)
				}
			}
		})
	}
}
