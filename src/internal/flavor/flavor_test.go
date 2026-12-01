package flavor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
)

func cfg(vertex *config.Vertex) *config.Config {
	return &config.Config{FlavorsDir: "/Users/me/sandboxes", HostClaudeDir: "/Users/me/.claude", P10kFile: "/Users/me/.p10k.zsh", CPUs: 4, MemoryMiB: 4096, Vertex: vertex}
}

func TestClaude(t *testing.T) {
	f, err := Get("claude-sandbox", cfg(nil))
	if err != nil {
		t.Fatal(err)
	}
	if f.Dir != "/Users/me/sandboxes/claude-sandbox" || f.Settings != "/Users/me/sandboxes/claude-sandbox/isolagent.toml" ||
		f.User != "claude" || f.StateDir != "/home/claude/.claude-data" || !slices.Equal(f.Agent, []string{"claude"}) {
		t.Errorf("got %+v", f)
	}
	want := []HostFile{
		{"/Users/me/.claude/CLAUDE.md", "/home/claude/.host-claude/CLAUDE.md"},
		{"/Users/me/.claude/settings.json", "/home/claude/.host-claude/settings.json"},
		{"/Users/me/.claude/settings.local.json", "/home/claude/.host-claude/settings.local.json"},
		{"/Users/me/.p10k.zsh", "/home/claude/.p10k.zsh"},
	}
	if !slices.Equal(f.HostFiles, want) {
		t.Errorf("host files %v", f.HostFiles)
	}
	if len(f.Env) != 0 {
		t.Errorf("env without [vertex]: %q, want none", f.Env)
	}
}

func TestClaudeWithVertex(t *testing.T) {
	f, _ := Get("claude-sandbox", cfg(&config.Vertex{ProjectID: "my-gcp-project", Region: "us-east5"}))
	want := []string{"CLAUDE_CODE_USE_VERTEX=1", "ANTHROPIC_VERTEX_PROJECT_ID=my-gcp-project", "CLOUD_ML_REGION=us-east5"}
	if !slices.Equal(f.Env, want) {
		t.Errorf("env %q, want %q", f.Env, want)
	}
}

func TestForImage(t *testing.T) {
	if f, err := ForImage("/repo/images/claude-sandbox.ext4", cfg(nil)); err != nil || f.Name != "claude-sandbox" {
		t.Errorf("got %+v, %v", f, err)
	}
	// A name without an agent is an agent-neutral flavor.
	if f, err := ForImage("images/mystery.ext4", cfg(nil)); err != nil || f.User != "agent" || f.Agent != nil || f.StateDir != "" {
		t.Errorf("agent-neutral: %+v, %v", f, err)
	}
	if _, err := ForImage("images/kits.ext4", cfg(nil)); err == nil || !strings.Contains(err.Error(), "holds the kits") {
		t.Errorf("kits: %v", err)
	}
}

func TestGetByName(t *testing.T) {
	tests := []struct {
		name, user, wantErr string
	}{
		{"claude-sandbox", "claude", ""},
		{"claude-python", "claude", ""},
		{"claude", "claude", ""},
		{"opencode-go-1", "opencode", ""},
		{"foo-bar", "agent", ""},   // agent-neutral: its agent, if any, is a kit
		{"claudette", "agent", ""}, // claudette isn't claude
		{"kits", "", "holds the kits"},
		{"Claude-x", "", "lowercase"},
		{"claude_x", "", "lowercase"},
		{"claude-", "", "single dashes"},
		{"claude--x", "", "single dashes"},
		{"../claude", "", "lowercase"},
		{"", "", "lowercase"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := Get(tt.name, cfg(nil))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			// The name, not the agent, places the flavor: its own dir, allowlist and image.
			if err != nil || f.Name != tt.name || f.User != tt.user || f.Dir != "/Users/me/sandboxes/"+tt.name ||
				f.Settings != "/Users/me/sandboxes/"+tt.name+"/isolagent.toml" {
				t.Errorf("got %+v, %v", f, err)
			}
		})
	}
}

func TestNames(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"opencode-sandbox", "claude-sandbox", "claude-python", "notes", "Claude-x"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "claude-file"), nil, 0o644); err != nil { // a file, not a flavor
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "claude-sandbox"), filepath.Join(dir, "claude-link")); err != nil {
		t.Fatal(err)
	}
	c := cfg(nil)
	c.FlavorsDir = dir
	got, err := Names(c)
	if want := []string{"claude-link", "claude-python", "claude-sandbox", "opencode-sandbox"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Names = %q, %v; want %q", got, err, want)
	}
	c.FlavorsDir = filepath.Join(dir, "missing")
	if _, err := Names(c); err == nil || !strings.Contains(err.Error(), "flavors_dir") {
		t.Errorf("missing flavors_dir: %v", err)
	}
}

func TestOpencode(t *testing.T) {
	f, err := Get("opencode-sandbox", cfg(nil))
	if err != nil {
		t.Fatal(err)
	}
	if f.Dir != "/Users/me/sandboxes/opencode-sandbox" || f.Settings != "/Users/me/sandboxes/opencode-sandbox/isolagent.toml" ||
		f.User != "opencode" || f.StateDir != "/home/opencode/.local/share/opencode" || f.AWSConfig != "/home/opencode/.aws/config" ||
		!slices.Equal(f.Agent, []string{"opencode"}) || !slices.Equal(f.Continue, []string{"-c"}) || f.Resume != "-s" {
		t.Errorf("got %+v", f)
	}
	want := []HostFile{
		{"/Users/me/.claude/CLAUDE.md", "/home/opencode/.host-claude/CLAUDE.md"},
		{"/Users/me/.p10k.zsh", "/home/opencode/.p10k.zsh"},
	}
	if !slices.Equal(f.HostFiles, want) || len(f.Env) != 0 {
		t.Errorf("host files %v env %q", f.HostFiles, f.Env)
	}
	if f.DB == nil || *f.DB != (DB{File: "opencode.db", Env: "OPENCODE_DB"}) {
		t.Errorf("db %+v; want opencode.db moved with OPENCODE_DB", f.DB)
	}
	if c, _ := Get("claude-sandbox", cfg(nil)); c.DB != nil {
		t.Errorf("claude has a db %+v; its state is plain files", c.DB)
	}
	f, _ = Get("opencode-sandbox", cfg(&config.Vertex{ProjectID: "p", Region: "europe-west1"}))
	wantEnv := []string{"GOOGLE_CLOUD_PROJECT=p", "GOOGLE_VERTEX_PROJECT=p", "ANTHROPIC_VERTEX_PROJECT_ID=p", "GOOGLE_VERTEX_LOCATION=europe-west1", "VERTEX_LOCATION=europe-west1"}
	if !slices.Equal(f.Env, wantEnv) {
		t.Errorf("vertex env %q", f.Env)
	}
	if f, err := ForImage("images/opencode-sandbox.ext4", cfg(nil)); err != nil || f.Name != "opencode-sandbox" {
		t.Errorf("ForImage: %+v %v", f, err)
	}
}

func TestCursor(t *testing.T) {
	c := cfg(&config.Vertex{ProjectID: "p", Region: "europe-west1"})
	c.Bedrock = &config.Bedrock{Region: "eu-north-1"}
	f, err := Get("cursor-sandbox", c)
	if err != nil {
		t.Fatal(err)
	}
	if f.User != "cursor" || f.StateDir != "/home/cursor/.cursor" || !slices.Equal(f.Agent, []string{"cursor-agent"}) ||
		!slices.Equal(f.Continue, []string{"--continue"}) || f.Resume != "--resume" || f.DB != nil {
		t.Errorf("got %+v", f)
	}
	// Cursor's models go through Cursor's backend: [vertex] and [bedrock] add nothing.
	if !slices.Equal(f.HostFiles, []HostFile{{"/Users/me/.p10k.zsh", "/home/cursor/.p10k.zsh"}}) || len(f.Env) != 0 {
		t.Errorf("host files %v env %q", f.HostFiles, f.Env)
	}
}

func TestBedrockEnv(t *testing.T) {
	const opus, sonnet, haiku = "eu.anthropic.claude-opus-x", "eu.anthropic.claude-sonnet-x", "eu.anthropic.claude-haiku-x"
	tests := []struct {
		name    string
		bedrock config.Bedrock
		claude  []string
		// opencode: its env apart from OPENCODE_CONFIG_CONTENT, then that config's model keys
		opencode          []string
		model, smallModel string
	}{
		{"API-key mode", config.Bedrock{Region: "eu-north-1"},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"},
			[]string{"AWS_REGION=eu-north-1"}, "", ""},
		{"role mode", config.Bedrock{Region: "eu-north-1", Account: "prod"},
			[]string{"AWS_REGION=eu-north-1", "AWS_PROFILE=prod", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"},
			[]string{"AWS_REGION=eu-north-1", "AWS_PROFILE=prod"}, "", ""},
		{"all slots", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Opus: opus, Sonnet: sonnet, Haiku: haiku}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL=" + opus, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + sonnet, "ANTHROPIC_DEFAULT_HAIKU_MODEL=" + haiku},
			[]string{"AWS_REGION=eu-north-1"}, "amazon-bedrock/" + opus, "amazon-bedrock/" + haiku},
		{"sonnet only", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Sonnet: sonnet}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_SONNET_MODEL=" + sonnet},
			[]string{"AWS_REGION=eu-north-1"}, "amazon-bedrock/" + sonnet, ""},
		{"start: a slot with an id", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Start: "sonnet", Sonnet: sonnet}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_SONNET_MODEL=" + sonnet, "ANTHROPIC_MODEL=sonnet"},
			[]string{"AWS_REGION=eu-north-1"}, "amazon-bedrock/" + sonnet, ""},
		{"start: a slot without an id", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Start: "haiku"}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_MODEL=haiku"},
			[]string{"AWS_REGION=eu-north-1"}, "", ""}, // opencode doesn't know the alias: /models picks
		{"start: an id", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Start: "eu.anthropic.claude-other"}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_MODEL=eu.anthropic.claude-other"},
			[]string{"AWS_REGION=eu-north-1"}, "amazon-bedrock/eu.anthropic.claude-other", ""},
		{"models.opencode: opencode on another model, Claude Code untouched", config.Bedrock{Region: "us-east-1", Models: config.BedrockModels{Start: "opus", Opus: opus, Opencode: "us.openai.gpt-6.1-sol"}},
			[]string{"AWS_REGION=us-east-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL=" + opus, "ANTHROPIC_MODEL=opus"},
			[]string{"AWS_REGION=us-east-1"}, "amazon-bedrock/us.openai.gpt-6.1-sol", ""},
		{"models.opencode as a slot", config.Bedrock{Region: "us-east-1", Models: config.BedrockModels{Start: "opus", Opus: opus, Sonnet: sonnet, Opencode: "sonnet"}},
			[]string{"AWS_REGION=us-east-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL=" + opus, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + sonnet, "ANTHROPIC_MODEL=opus"},
			[]string{"AWS_REGION=us-east-1"}, "amazon-bedrock/" + sonnet, ""},
		{"start decides over the opus id", config.Bedrock{Region: "eu-north-1", Models: config.BedrockModels{Start: "sonnet", Opus: opus, Sonnet: sonnet}},
			[]string{"AWS_REGION=eu-north-1", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL=" + opus, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + sonnet, "ANTHROPIC_MODEL=sonnet"},
			[]string{"AWS_REGION=eu-north-1"}, "amazon-bedrock/" + sonnet, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := cfg(nil)
			c.Bedrock = &tt.bedrock
			f, _ := Get("claude-sandbox", c)
			if !slices.Equal(f.Env, tt.claude) {
				t.Errorf("claude env %q\nwant %q", f.Env, tt.claude)
			}

			f, _ = Get("opencode-sandbox", c)
			n := len(f.Env) - 1
			if n < 0 || !strings.HasPrefix(f.Env[n], "OPENCODE_CONFIG_CONTENT=") {
				t.Fatalf("opencode env %q: OPENCODE_CONFIG_CONTENT should come last", f.Env)
			}
			if !slices.Equal(f.Env[:n], tt.opencode) {
				t.Errorf("opencode env %q, want %q", f.Env[:n], tt.opencode)
			}
			var oc struct {
				EnabledProviders []string `json:"enabled_providers"`
				Autoupdate       *bool    `json:"autoupdate"`
				Model            string   `json:"model"`
				SmallModel       string   `json:"small_model"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(f.Env[n], "OPENCODE_CONFIG_CONTENT=")), &oc); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(oc.EnabledProviders, []string{"amazon-bedrock"}) || oc.Autoupdate == nil || *oc.Autoupdate ||
				oc.Model != tt.model || oc.SmallModel != tt.smallModel {
				t.Errorf("opencode config %+v, want model %q small_model %q", oc, tt.model, tt.smallModel)
			}
		})
	}
	// No [bedrock]: TestClaude and TestOpencode check that there's no provider env at all.
}

// WithConfig swaps only the model env: a flavor resolved with [bedrock] gets
// no Bedrock env when the sandbox uses the subscription, and back.
func TestWithConfig(t *testing.T) {
	withBedrock := cfg(nil)
	withBedrock.Bedrock = &config.Bedrock{Region: "eu-north-1"}
	f, _ := Get("claude-sandbox", withBedrock)
	if !slices.Contains(f.Env, "CLAUDE_CODE_USE_BEDROCK=1") {
		t.Fatalf("env %q", f.Env)
	}
	plain := f.WithConfig(cfg(nil))
	if len(plain.Env) != 0 || plain.Name != f.Name || plain.StateDir != f.StateDir {
		t.Errorf("subscription: %+v", plain)
	}
	if back := plain.WithConfig(withBedrock); !slices.Contains(back.Env, "AWS_REGION=eu-north-1") {
		t.Errorf("bedrock again: %q", back.Env)
	}
}

func TestNamesAgentNeutral(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"ai-all", "notes", "kits"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
		os.WriteFile(filepath.Join(dir, d, "Dockerfile"), []byte("FROM debian\n"), 0o644)
	}
	os.Remove(filepath.Join(dir, "notes", "Dockerfile")) // notes/ has none: not a flavor
	c := cfg(nil)
	c.FlavorsDir = dir
	if got, err := Names(c); err != nil || !slices.Equal(got, []string{"ai-all"}) {
		t.Errorf("Names = %q, %v", got, err)
	}
}

func TestFromDirNeedsAnAgent(t *testing.T) {
	if _, err := FromDir("/p/.isolagent/ai-all", cfg(nil)); err == nil || !strings.Contains(err.Error(), "must start with an agent") {
		t.Errorf("project flavor without an agent: %v", err)
	}
}

func TestWithKits(t *testing.T) {
	c := cfg(nil)
	c.Bedrock = &config.Bedrock{Region: "eu-west-1"}
	f, _ := Get("ai-all", c)
	codex := &config.KitAgent{Command: []string{"codex"}, Continue: []string{"resume", "--last"}, Resume: "resume"}
	kits := []Kit{{Name: "node"}, {Name: "claude", State: ".claude-data"}, {Name: "codex", State: ".codex", StatePerSandbox: true, Agent: codex}}
	g, err := f.WithKits(kits, "codex", c)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.Agent, []string{"codex"}) || !slices.Equal(g.Continue, []string{"resume", "--last"}) || g.Resume != "resume" {
		t.Errorf("agent %q %q %q", g.Agent, g.Continue, g.Resume)
	}
	wantStates := []KitState{{"claude", "/home/agent/.claude-data", false}, {"codex", "/home/agent/.codex", true}}
	if !slices.Equal(g.KitStates, wantStates) {
		t.Errorf("states %+v", g.KitStates)
	}
	// The claude kit gets Claude Code's Bedrock env and host files, in the agent user's home.
	if !slices.Contains(g.Env, "CLAUDE_CODE_USE_BEDROCK=1") {
		t.Errorf("env %q", g.Env)
	}
	if !slices.ContainsFunc(g.HostFiles, func(h HostFile) bool { return h.Guest == "/home/agent/.host-claude/CLAUDE.md" }) {
		t.Errorf("host files %+v", g.HostFiles)
	}
	// Model access chosen per sandbox keeps the kits' env.
	if h := g.WithConfig(cfg(nil)); slices.Contains(h.Env, "CLAUDE_CODE_USE_BEDROCK=1") {
		t.Errorf("WithConfig without Bedrock kept it: %q", h.Env)
	}
	if h := g.WithConfig(c); !slices.Contains(h.Env, "CLAUDE_CODE_USE_BEDROCK=1") {
		t.Errorf("WithConfig with Bedrock lost it: %q", h.Env)
	}
	// No agent key: run starts what the image's CMD says.
	if g, _ := f.WithKits(kits, "", c); g.Agent != nil {
		t.Errorf("no agent key: %q", g.Agent)
	}
	for _, bad := range []string{"node", "gemini"} {
		if _, err := f.WithKits(kits, bad, c); err == nil || !strings.Contains(err.Error(), "no agent kit") {
			t.Errorf("agent %q: %v", bad, err)
		}
	}
	// A claude kit in a claude flavor doesn't add Claude Code's env twice.
	cf, _ := Get("claude-sandbox", c)
	if g, _ := cf.WithKits(kits, "", c); len(slices.DeleteFunc(slices.Clone(g.Env), func(e string) bool { return e != "CLAUDE_CODE_USE_BEDROCK=1" })) != 1 {
		t.Errorf("env twice: %q", g.Env)
	}
}
