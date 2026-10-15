package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
	"github.com/kipinasoftware/isolagent/internal/flavor"
)

func TestAgentEnv(t *testing.T) {
	c := creds.Result{Env: []string{"GIT_AUTHOR_NAME=Erkka", "GH_TOKEN=gho_x"}}

	// This Mac: no [vertex]. Proxy and credentials, but nothing about Vertex or Google.
	cfg := &config.Config{FlavorsDir: "/f", HostClaudeDir: "/h/.claude", P10kFile: "/h/.p10k.zsh"}
	f, _ := flavor.Get("claude-sandbox", cfg)
	env := agentEnv(cfg, f, c, false)
	if !slices.Contains(env, "HTTPS_PROXY=http://127.0.0.1:3128") || !slices.Contains(env, "GH_TOKEN=gho_x") || !slices.Contains(env, "GIT_AUTHOR_NAME=Erkka") {
		t.Errorf("env %q lacks the proxy or credentials", env)
	}
	for _, e := range env {
		if strings.Contains(e, "VERTEX") || strings.HasPrefix(e, "GCE_") || strings.HasPrefix(e, "CLOUD_ML") {
			t.Errorf("without [vertex], env has %s", e)
		}
	}

	// With [vertex]: the Vertex settings and the credential endpoint, no credentials file.
	cfg.Vertex = &config.Vertex{ProjectID: "my-gcp-project", Region: "global"}
	f, _ = flavor.Get("claude-sandbox", cfg)
	env = agentEnv(cfg, f, c, false)
	for _, want := range []string{"GCE_METADATA_HOST=127.0.0.1:8181", "CLAUDE_CODE_USE_VERTEX=1", "ANTHROPIC_VERTEX_PROJECT_ID=my-gcp-project", "CLOUD_ML_REGION=global"} {
		if !slices.Contains(env, want) {
			t.Errorf("with [vertex], env lacks %s", want)
		}
	}
	for _, e := range env {
		if strings.HasPrefix(e, "GOOGLE_APPLICATION_CREDENTIALS=") {
			t.Errorf("env points at a credentials file: %s", e)
		}
	}
}

func TestAWSEnvAndEndpoint(t *testing.T) {
	cfg := &config.Config{FlavorsDir: "/f", HostClaudeDir: "/h/.claude", P10kFile: "/h/.p10k.zsh",
		AWS: &config.AWS{Profile: "my-sso", Region: "eu-west-1", RoleName: "r", Accounts: []string{"111111111111:prod"}}}
	f, _ := flavor.Get("claude-sandbox", cfg)
	env := agentEnv(cfg, f, creds.Result{}, false)
	for _, want := range []string{"AWS_REGION=eu-west-1", "AWS_DEFAULT_REGION=eu-west-1", "AWS_SDK_LOAD_CONFIG=1", "AWS_EC2_METADATA_DISABLED=true"} {
		if !slices.Contains(env, want) {
			t.Errorf("env %q lacks %s", env, want)
		}
	}
	for _, e := range env {
		if strings.HasPrefix(e, "GCE_") || strings.HasPrefix(e, "AWS_ACCESS_KEY") {
			t.Errorf("env has %s", e)
		}
	}
	md, awsConfig, err := credentialEndpoint(cfg)
	if err != nil || md == nil || md.AWS == nil || md.Token != nil || !strings.Contains(awsConfig, "[profile prod]") {
		t.Errorf("endpoint %+v config %q err %v", md, awsConfig, err)
	}
	if md, _, _ := credentialEndpoint(&config.Config{}); md != nil {
		t.Error("an endpoint without [vertex] or [aws]")
	}
	cfg.AWS.Accounts = []string{"not-an-account"}
	if _, _, err := credentialEndpoint(cfg); err == nil {
		t.Error("a bad account accepted")
	}
}

func TestZoneFromLink(t *testing.T) {
	for link, want := range map[string]string{
		"/var/db/timezone/zoneinfo/Europe/Helsinki":   "Europe/Helsinki",
		"/usr/share/zoneinfo/America/Argentina/Salta": "America/Argentina/Salta",
		"/var/db/timezone/zoneinfo/UTC":               "UTC",
		"/etc/somewhere/else":                         "",
		"/x/zoneinfo/../../etc/passwd":                "",
		"":                                            "",
	} {
		if got := zoneFromLink(link); got != want {
			t.Errorf("zoneFromLink(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestAgentEnvTrustCA(t *testing.T) {
	cfg := &config.Config{FlavorsDir: "/f", HostClaudeDir: "/h/.claude", P10kFile: "/h/.p10k.zsh"}
	f, _ := flavor.Get("claude-sandbox", cfg)
	env := agentEnv(cfg, f, creds.Result{}, true)
	for _, want := range []string{"NODE_EXTRA_CA_CERTS=/usr/local/share/ca-certificates/isolagent.crt", "REQUESTS_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt"} {
		if !slices.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	for _, e := range agentEnv(cfg, f, creds.Result{}, false) {
		if strings.HasPrefix(e, "NODE_EXTRA_CA_CERTS=") {
			t.Error("CA env without anything to inject")
		}
	}
}
