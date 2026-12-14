package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// flavors is the one required line, for tests about the other keys.
const flavors = "flavors_dir = \"~/flavors\"\n"

func load(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path, "/Users/me")
}

func TestDefaults(t *testing.T) {
	c, err := load(t, flavors)
	if err != nil {
		t.Fatal(err)
	}
	if c.FlavorsDir != "/Users/me/flavors" || c.HostClaudeDir != "/Users/me/.claude" || c.P10kFile != "/Users/me/.p10k.zsh" ||
		c.CPUs != 4 || c.MemoryMiB != 4096 || fmt.Sprint(c.TunnelPorts) != "[55432 63799 44443 8080]" {
		t.Errorf("got %+v", *c)
	}
	if c.Vertex != nil {
		t.Error("vertex configured by default")
	}
}

// A missing file is an empty config: the error says which file needs flavors_dir.
func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.toml")
	if _, err := Load(path, "/Users/me"); err == nil || !strings.Contains(err.Error(), path+": flavors_dir isn't set") {
		t.Errorf("got %v", err)
	}
}

func TestFullFile(t *testing.T) {
	c, err := load(t, `
flavors_dir = "~/src/sandboxes"
host_claude_dir = "/opt/claude-config"
p10k_file = "~/.config/p10k.zsh"
cpus = 6
memory_mib = 8192

[vertex]
project_id = "my-gcp-project"
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.FlavorsDir != "/Users/me/src/sandboxes" || c.HostClaudeDir != "/opt/claude-config" || c.P10kFile != "/Users/me/.config/p10k.zsh" || c.CPUs != 6 || c.MemoryMiB != 8192 {
		t.Errorf("got %+v", c)
	}
	if c.Vertex == nil || c.Vertex.ProjectID != "my-gcp-project" || c.Vertex.Region != "global" {
		t.Errorf("vertex %+v, want the project and the default region", c.Vertex)
	}
}

func TestRejects(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"no flavors_dir", "cpus = 4\n", "flavors_dir isn't set"},
		{"unknown key", "cpu = 4\n", "unknown keys: cpu"},
		{"unknown key in a table", flavors + "[vertex]\nproject_id = \"p\"\nzone = \"x\"\n", "unknown keys: vertex.zone"},
		{"wrong type", flavors + "cpus = \"four\"\n", "cpus"},
		{"relative path", "flavors_dir = \"git/sandboxes\"\n", "absolute path"},
		{"vertex without project", flavors + "[vertex]\nregion = \"us-east5\"\n", "needs project_id"},
		{"too little memory", flavors + "memory_mib = 256\n", "at least 512"},
		{"tunnel port out of range", flavors + "tunnel_ports = [70000]\n", "isn't usable"},
		{"tunnel port taken by isolagent", flavors + "tunnel_ports = [3128]\n", "isn't usable"},
		{"not TOML", "this is = = not toml\n", "config.toml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := load(t, tt.body); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestTunnelPorts(t *testing.T) {
	c, err := load(t, flavors+"tunnel_ports = [5432]\n")
	if err != nil || fmt.Sprint(c.TunnelPorts) != "[5432]" {
		t.Errorf("got %v, %v", c.TunnelPorts, err)
	}
	c, err = load(t, flavors+"tunnel_ports = []\n") // explicitly none
	if err != nil || len(c.TunnelPorts) != 0 {
		t.Errorf("empty list: got %v, %v", c.TunnelPorts, err)
	}
}

func TestAWS(t *testing.T) {
	c, err := load(t, flavors+"[aws]\naccounts = [\"111111111111:prod\", \"222222222222\"]\nprofile = \"my-sso\"\n")
	if err != nil {
		t.Fatal(err)
	}
	a := c.AWS
	if a == nil || a.Profile != "my-sso" || a.Region != "us-east-1" || a.RoleName != "sandbox-readonly-role" || len(a.Accounts) != 2 {
		t.Errorf("got %+v", a)
	}
	if _, err := load(t, flavors+"[aws]\nprofile = \"x\"\n"); err == nil || !strings.Contains(err.Error(), "needs accounts") {
		t.Errorf("no accounts: %v", err)
	}
}

func TestBedrock(t *testing.T) {
	const aws = "[aws]\naccounts = [\"111111111111:prod\", \"222222222222\"]\n"
	tests := []struct {
		name, body string
		want       Bedrock // when err is ""
		err        string
	}{
		{"API-key mode", "[bedrock]\nregion = \"eu-north-1\"\n", Bedrock{Region: "eu-north-1"}, ""},
		{"role mode, by alias", aws + "[bedrock]\nregion = \"eu-north-1\"\naccount = \"prod\"\n",
			Bedrock{Region: "eu-north-1", Account: "prod"}, ""},
		{"role mode, by id", aws + "[bedrock]\nregion = \"eu-north-1\"\naccount = \"222222222222\"\n",
			Bedrock{Region: "eu-north-1", Account: "222222222222"}, ""},
		{"model pins", "[bedrock]\nregion = \"us-gov-west-1\"\n[bedrock.models]\nopus = \"us-gov.anthropic.claude-opus-4-8\"\nhaiku = \"arn:aws:bedrock:us-gov-west-1:111111111111:application-inference-profile/abc\"\n",
			Bedrock{Region: "us-gov-west-1", Models: BedrockModels{Opus: "us-gov.anthropic.claude-opus-4-8", Haiku: "arn:aws:bedrock:us-gov-west-1:111111111111:application-inference-profile/abc"}}, ""},
		{"start: a slot", "[bedrock]\nregion = \"eu-north-1\"\n[bedrock.models]\nstart = \"sonnet\"\n", Bedrock{Region: "eu-north-1", Models: BedrockModels{Start: "sonnet"}}, ""},
		{"opencode's own model", "[bedrock]\nregion = \"us-east-1\"\n[bedrock.models]\nstart = \"opus\"\nopencode = \"us.openai.gpt-6.1-sol\"\n",
			Bedrock{Region: "us-east-1", Models: BedrockModels{Start: "opus", Opencode: "us.openai.gpt-6.1-sol"}}, ""},
		{"opencode model with a space", "[bedrock]\nregion = \"us-east-1\"\n[bedrock.models]\nopencode = \"gpt 6\"\n", Bedrock{}, "models.opencode = "},
		{"start: an id", "[bedrock]\nregion = \"eu-north-1\"\n[bedrock.models]\nstart = \"eu.anthropic.claude-sonnet-x\"\n",
			Bedrock{Region: "eu-north-1", Models: BedrockModels{Start: "eu.anthropic.claude-sonnet-x"}}, ""},
		{"start with a space", "[bedrock]\nregion = \"eu-north-1\"\n[bedrock.models]\nstart = \"son net\"\n", Bedrock{}, "models.start = "},
		{"the old flat keys", "[bedrock]\nregion = \"eu-north-1\"\nmodel = \"opus\"\nopus = \"x\"\n", Bedrock{}, "unknown keys: bedrock.model, bedrock.opus"},
		{"no region", "[bedrock]\naccount = \"prod\"\n", Bedrock{}, "needs region"},
		{"region with spaces", "[bedrock]\nregion = \"eu north 1\"\n", Bedrock{}, "not an AWS region"},
		{"region in capitals", "[bedrock]\nregion = \"EU-NORTH-1\"\n", Bedrock{}, "not an AWS region"},
		{"region with a host name", "[bedrock]\nregion = \"eu-north-1.evil.com\"\n", Bedrock{}, "not an AWS region"},
		{"account without [aws]", "[bedrock]\nregion = \"eu-north-1\"\naccount = \"prod\"\n", Bedrock{}, "isn't one of [aws] accounts"},
		{"account not in [aws]", aws + "[bedrock]\nregion = \"eu-north-1\"\naccount = \"staging\"\n", Bedrock{}, "isn't one of [aws] accounts"},
		{"with vertex, no default", "[vertex]\nproject_id = \"p\"\n[bedrock]\nregion = \"eu-north-1\"\n", Bedrock{}, "set model_access"},
		{"model with a space", "[bedrock]\nregion = \"eu-north-1\"\n[bedrock.models]\nopus = \"eu.anthropic x\"\n", Bedrock{}, "models.opus"},
		{"model with a newline", "[bedrock]\nregion = \"eu-north-1\"\n[bedrock.models]\nsonnet = \"eu.anthropic\\n\"\n", Bedrock{}, "models.sonnet"},
		{"unknown key", "[bedrock]\nregoin = \"eu-north-1\"\n", Bedrock{}, "unknown keys: bedrock.regoin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := load(t, flavors+tt.body)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("got %v, want an error containing %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Bedrock == nil || *c.Bedrock != tt.want {
				t.Errorf("got %+v, want %+v", c.Bedrock, tt.want)
			}
		})
	}
	if c, err := load(t, flavors); err != nil || c.Bedrock != nil {
		t.Errorf("bedrock configured by default: %+v, %v", c.Bedrock, err)
	}
}

func TestSecrets(t *testing.T) {
	c, err := load(t, flavors+`[secrets]
GH_TOKEN       = { command = ["vault", "kv", "get", "-field=token", "secret/github"] }
LINEAR_API_KEY = { ref = "op://Work/Linear/api-key" }
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"GH_TOKEN":       {"vault", "kv", "get", "-field=token", "secret/github"},
		"LINEAR_API_KEY": {"op", "read", "op://Work/Linear/api-key"}, // a ref becomes op read
	}
	if got := c.SecretCommands(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("commands %q, want %q", got, want)
	}
	if c, _ := load(t, flavors); len(c.SecretCommands()) != 0 {
		t.Errorf("secrets without [secrets]: %q", c.SecretCommands())
	}

	for _, tt := range []struct{ name, body, want string }{
		{"a secret isolagent doesn't read", `GITLAB_TOKEN = { command = ["x"] }`, "GITLAB_TOKEN: not a secret isolagent reads"},
		{"both", `GH_TOKEN = { command = ["x"], ref = "op://a/b/c" }`, "exactly one of command and ref"},
		{"neither", `GH_TOKEN = {}`, "exactly one of command and ref"},
		{"empty command", `GH_TOKEN = { command = [] }`, "exactly one of command and ref"},
		{"empty program", `GH_TOKEN = { command = [""] }`, "needs a program"},
		{"another manager's ref", `GH_TOKEN = { ref = "bw://github" }`, "only 1Password's op:// refs"},
		{"a typo", `GH_TOKEN = { cmd = ["x"] }`, "unknown keys: secrets.GH_TOKEN.cmd"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := load(t, flavors+"[secrets]\n"+tt.body+"\n"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestInject(t *testing.T) {
	c, err := load(t, flavors+`[inject]
MY_API_KEY = { hosts = ["API.Example.com.", ".internal.example"] }

[secrets]
MY_API_KEY = { ref = "op://Work/Proxy/key" }
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Inject["MY_API_KEY"].Hosts; fmt.Sprint(got) != fmt.Sprint([]string{"api.example.com", ".internal.example"}) {
		t.Errorf("hosts %q, want them normalized", got)
	}
	if got := c.SecretCommands()["MY_API_KEY"]; fmt.Sprint(got) != fmt.Sprint([]string{"op", "read", "op://Work/Proxy/key"}) {
		t.Errorf("[secrets] didn't take the [inject] name: %q", got)
	}

	for _, tt := range []struct{ name, body, want string }{
		{"not a variable name", `my-key = { hosts = ["api.example.com"] }`, "not an environment variable name"},
		{"a built-in one", `GH_TOKEN = { hosts = ["api.example.com"] }`, "reads this one itself"},
		{"no hosts", `MY_API_KEY = {}`, "needs hosts"},
		{"empty hosts", `MY_API_KEY = { hosts = [] }`, "needs hosts"},
		{"a URL", `MY_API_KEY = { hosts = ["https://api.example.com"] }`, "not a host name"},
		{"a bare dot", `MY_API_KEY = { hosts = ["."] }`, "not a host name"},
		{"a typo", `MY_API_KEY = { host = ["api.example.com"] }`, "unknown keys: inject.MY_API_KEY.host"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := load(t, flavors+"[inject]\n"+tt.body+"\n"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestModelAccess(t *testing.T) {
	const both = "[vertex]\nproject_id = \"p\"\n[bedrock]\nregion = \"eu-north-1\"\n"
	for _, tt := range []struct {
		name, body, want, err string
	}{
		{"nothing configured", "", Subscription, ""},
		{"bedrock alone, as before", "[bedrock]\nregion = \"eu-north-1\"\n", UseBedrock, ""},
		{"vertex alone, as before", "[vertex]\nproject_id = \"p\"\n", UseVertex, ""},
		{"bedrock configured, subscription by default", "model_access = \"subscription\"\n[bedrock]\nregion = \"eu-north-1\"\n", Subscription, ""},
		{"both, bedrock by default", "model_access = \"bedrock\"\n" + both, UseBedrock, ""},
		{"both, no default", both, "", "set model_access"},
		{"default not configured", "model_access = \"vertex\"\n[bedrock]\nregion = \"eu-north-1\"\n", "", "no [vertex]"},
		{"unknown value", "model_access = \"openai\"\n", "", "use subscription, bedrock or vertex"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := load(t, flavors+tt.body)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("got %v, want an error containing %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.DefaultModelAccess(); got != tt.want {
				t.Errorf("default %q, want %q", got, tt.want)
			}
		})
	}
}

// WithModelAccess keeps only the chosen provider, refuses an unconfigured
// one, and leaves the original config alone.
func TestWithModelAccess(t *testing.T) {
	c, err := load(t, flavors+"model_access = \"subscription\"\n[aws]\naccounts = [\"111111111111:prod\"]\n[vertex]\nproject_id = \"p\"\n[bedrock]\nregion = \"eu-north-1\"\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		m               string
		bedrock, vertex bool
	}{{Subscription, false, false}, {UseBedrock, true, false}, {UseVertex, false, true}} {
		e, err := c.WithModelAccess(tt.m)
		if err != nil {
			t.Fatalf("%s: %v", tt.m, err)
		}
		if (e.Bedrock != nil) != tt.bedrock || (e.Vertex != nil) != tt.vertex || e.AWS == nil {
			t.Errorf("%s: bedrock %v vertex %v aws %v", tt.m, e.Bedrock != nil, e.Vertex != nil, e.AWS != nil)
		}
	}
	if c.Bedrock == nil || c.Vertex == nil {
		t.Error("the original config was changed")
	}
	none, _ := load(t, flavors)
	if _, err := none.WithModelAccess(UseBedrock); err == nil || !strings.Contains(err.Error(), "no [bedrock]") {
		t.Errorf("unconfigured bedrock: %v", err)
	}
}

// #41: config.toml follows XDG_CONFIG_HOME; on Linux images, state and
// approvals (os.UserConfigDir) do too.
func TestPathFollowsXDG(t *testing.T) {
	home, xdg := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	want := filepath.Join(xdg, "isolagent", "config.toml")
	if got := Path(home); got != want {
		t.Errorf("Path = %s, want %s", got, want)
	}
	if runtime.GOOS != "darwin" {
		dir, _ := os.UserConfigDir()
		if filepath.Dir(Path(home)) != filepath.Join(dir, "isolagent") {
			t.Errorf("config.toml in %s, the other files in %s", filepath.Dir(Path(home)), dir)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", "relative/ignored")
	if got := Path(home); got != filepath.Join(home, ".config", "isolagent", "config.toml") {
		t.Errorf("a relative XDG_CONFIG_HOME: %s", got)
	}
}

// On macOS an absolute XDG_DATA_HOME moves the data out of ~/Library; Linux
// keeps it next to config.toml.
func TestDataBaseFollowsXDGDataOnMac(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	got, err := DataBase()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := os.UserConfigDir()
	if runtime.GOOS == "darwin" {
		want = xdg
	}
	if got != want {
		t.Errorf("DataBase = %s, want %s", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "relative/ignored")
	if got, _ := DataBase(); got == "relative/ignored" {
		t.Errorf("a relative XDG_DATA_HOME was used")
	}
}

// #44: ISOLAGENT_CONFIG names a config of its own, with relative paths taken
// from its folder and a namespace for its data; your own config is as before.
func TestSeparateConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // on Linux Path follows it: never write the tester's real config
	t.Setenv(EnvConfig, "")
	own := Path(home)
	if Namespace() != "" || Base(own) != "" {
		t.Errorf("your own config: namespace %q base %q", Namespace(), Base(own))
	}
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(own, []byte("flavors_dir = \"flavors\"\n"), 0o644)
	if _, err := Load(own, home); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Errorf("relative flavors_dir in your own config: %v", err)
	}

	repo := t.TempDir()
	sep := filepath.Join(repo, "tools", "isolagent.toml")
	os.MkdirAll(filepath.Dir(sep), 0o755)
	os.WriteFile(sep, []byte("flavors_dir = \"flavors\"\n"), 0o644)
	t.Chdir(repo)
	t.Setenv(EnvConfig, "tools/isolagent.toml") // relative: taken from the working dir
	if got := Path(home); got != sep {
		t.Errorf("Path = %s, want %s", got, sep)
	}
	ns := Namespace()
	if len(ns) != 12 || Base(sep) != filepath.Dir(sep) {
		t.Errorf("namespace %q base %q", ns, Base(sep))
	}
	c, err := Load(Path(home), home)
	if err != nil || c.FlavorsDir != filepath.Join(repo, "tools", "flavors") {
		t.Errorf("relative flavors_dir: %v, %v", c, err)
	}
	t.Setenv(EnvConfig, sep) // the same file, spelled absolute: the same namespace
	if Namespace() != ns {
		t.Errorf("namespace changed with the spelling: %s vs %s", Namespace(), ns)
	}
	t.Setenv(EnvConfig, filepath.Join(repo, "other.toml"))
	if Namespace() == ns {
		t.Error("two configs share a namespace")
	}
}
