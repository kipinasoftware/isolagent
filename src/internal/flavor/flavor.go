// Package flavor describes the sandbox flavors: what each image expects from
// the Mac. A flavor is a directory in flavors_dir; the start of its name
// picks the agent (claude-python runs Claude Code), and the rest is yours.
package flavor

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// Flavor is one flavor resolved against the config, with absolute Mac paths.
type Flavor struct {
	Name      string
	State     string     // the name of its agent state folder on the Mac; empty: Name
	Dir       string     // the flavor dir on the Mac: Dockerfile, isolagent.toml
	Settings  string     // the flavor's isolagent.toml: egress rules and what else its sandboxes share
	User      string     // the image's user
	StateDir  string     // guest path of the agent's persistent state
	AWSConfig string     // guest path of the AWS config isolagent writes with [aws]
	Agent     []string   // the command isolagent run starts
	Continue  []string   // added to Agent to continue the newest session (run -c)
	Resume    string     // the flag that resumes a session by id (run -s <id>)
	HostFiles []HostFile // pushed in at start, when they exist on the Mac
	Env       []string   // the flavor's own env for the agent
	// DB is the agent's SQLite database, when it keeps its state in one: its
	// file name in StateDir, and the env var that moves it. Two sandboxes
	// can't write one SQLite file through two virtio-fs mounts (WAL mode
	// coordinates writers through a shared memory map, which VMs don't
	// share), so each sandbox gets its own under StateDir/instances/<name>/.
	DB *DB
	// KitStates are the state folders of the image's kits (WithKits).
	KitStates []KitState
	// knownKits are the image's kits named after a built-in agent other than
	// the flavor's own: they get that agent's model env (WithConfig).
	knownKits []string
}

// KitState is a kit's state folder: Guest, in the image user's home, is
// kept on the Mac across runs, one per flavor or, with PerSandbox, one per
// sandbox.
type KitState struct {
	Kit, Guest string
	PerSandbox bool
}

// Kit is what a flavor takes from a kit built into its image.
type Kit struct {
	Name, State     string
	StatePerSandbox bool
	Agent           *config.KitAgent // nil: not an agent kit
}

// DB names an agent's database file and the env var that relocates it.
type DB struct{ File, Env string }

// HostFile maps a Mac file to its guest path.
type HostFile struct{ Host, Guest string }

// agents maps the first part of a flavor name to how isolagent drives that agent.
var agents = map[string]func(name, dir string, c *config.Config) Flavor{
	"claude":   claude,
	"opencode": opencode,
	"cursor":   cursor,
}

// validName keeps names safe in file names, instance names and socket paths.
var validName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// KitsFolder is the folder next to the flavors that holds their kits, so no
// flavor can have its name.
const KitsFolder = "kits"

// CheckName says whether name can be a flavor: lowercase letters, digits
// and single dashes. A name that starts with a known agent (claude-python)
// runs that agent; any other is an agent-neutral flavor, whose agent, if
// any, is one of its kits.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("flavor %q: use lowercase letters, digits and single dashes", name)
	}
	if name == KitsFolder {
		return fmt.Errorf("flavor %q: %s/ holds the kits, so no flavor can have that name", name, KitsFolder)
	}
	return nil
}

// checkAgentName is CheckName for a flavor that must name its agent: a
// project's own, which can't have kits.
func checkAgentName(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if agent, _, _ := strings.Cut(name, "-"); agents[agent] == nil {
		return fmt.Errorf("flavor %q: the name must start with an agent (%s)", name, strings.Join(slices.Sorted(maps.Keys(agents)), ", "))
	}
	return nil
}

// Get resolves the named flavor against the config. The part of the name
// before the first - is the agent: claude, claude-sandbox and claude-python
// all run Claude Code, each with its own image and agent state. Without a
// known agent there, the flavor is agent-neutral (neutral).
func Get(name string, c *config.Config) (Flavor, error) {
	if err := CheckName(name); err != nil {
		return Flavor{}, err
	}
	agent, _, _ := strings.Cut(name, "-")
	mk := agents[agent]
	if mk == nil {
		mk = neutral
	}
	return mk(name, filepath.Join(c.FlavorsDir, name), c), nil
}

// FromDir resolves a flavor kept in a project's repository (flavor in its
// .isolagent.toml). As in flavors_dir, the directory's name picks the agent,
// which it must name: a project's flavor can't have kits.
// Its agent state is <agent>-sandbox's, so one login serves every project.
func FromDir(dir string, c *config.Config) (Flavor, error) {
	name := filepath.Base(dir)
	if err := checkAgentName(name); err != nil {
		return Flavor{}, err
	}
	agent, _, _ := strings.Cut(name, "-")
	f := agents[agent](name, dir, c)
	f.State = agent + "-sandbox"
	return f, nil
}

// WithConfig is f with its agent's model env (Vertex, Bedrock or none)
// taken from c: for a sandbox whose model access differs from the one f was
// resolved with (config.Config.WithModelAccess).
func (f Flavor) WithConfig(c *config.Config) Flavor {
	f.Env = nil
	if mk := agents[f.agent()]; mk != nil {
		f.Env = mk(f.Name, f.Dir, c).Env
	}
	for _, k := range f.knownKits {
		f.Env = append(f.Env, agents[k](f.Name, f.Dir, c).Env...)
	}
	return f
}

// agent is the built-in agent the flavor's name starts with, or "".
func (f Flavor) agent() string { return AgentOf(f.Name) }

// AgentOf is the built-in agent a flavor name starts with (claude,
// opencode, cursor), or "" for an agent-neutral flavor.
func AgentOf(name string) string {
	a, _, _ := strings.Cut(name, "-")
	if agents[a] == nil {
		return ""
	}
	return a
}

// WithKits is f with the kits built into its image, in their order: each
// kit's state folder; for a kit named after a built-in agent (claude,
// opencode), that agent's model env and host files, in the image user's
// home; and when agent (the flavor's agent key) names a kit, that kit's
// [agent] as what run starts.
func (f Flavor) WithKits(kits []Kit, agent string, c *config.Config) (Flavor, error) {
	home := path.Join("/home", f.User)
	f.KitStates, f.knownKits = nil, nil
	var picked *Kit
	for i, k := range kits {
		if k.State != "" {
			f.KitStates = append(f.KitStates, KitState{Kit: k.Name, Guest: path.Join(home, k.State), PerSandbox: k.StatePerSandbox})
		}
		if k.Name == agent {
			picked = &kits[i]
		}
		mk := agents[k.Name]
		if mk == nil || k.Name == f.agent() {
			continue
		}
		f.knownKits = append(f.knownKits, k.Name)
		builtin := mk(f.Name, f.Dir, c)
		for _, hf := range builtin.HostFiles {
			guest := home + strings.TrimPrefix(hf.Guest, "/home/"+builtin.User)
			if !slices.ContainsFunc(f.HostFiles, func(h HostFile) bool { return h.Guest == guest }) {
				f.HostFiles = append(f.HostFiles, HostFile{hf.Host, guest})
			}
		}
	}
	if agent != "" {
		if picked == nil || picked.Agent == nil {
			return f, fmt.Errorf("flavor %s: agent = %q, but its image has no agent kit of that name: list it in kits (with an [agent] table in its isolagent.toml) and rebuild", f.Name, agent)
		}
		f.Agent, f.Continue, f.Resume = picked.Agent.Command, picked.Agent.Continue, picked.Agent.Resume
	}
	return f.WithConfig(c), nil
}

// Names lists the flavors in flavors_dir: the directories whose names Get
// accepts, sorted. Anything else there (notes/, a README) is ignored.
func Names(c *config.Config) ([]string, error) {
	entries, err := os.ReadDir(c.FlavorsDir)
	if err != nil {
		return nil, fmt.Errorf("flavors_dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		f, err := Get(e.Name(), c)
		if err != nil {
			continue
		}
		// Stat, not e.IsDir: a flavor may be a symlink to a directory. An
		// agent-neutral one needs a Dockerfile, so notes/ isn't a flavor.
		if fi, err := os.Stat(f.Dir); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(f.Dir, "Dockerfile")); err != nil && f.agent() == "" {
			continue
		}
		names = append(names, e.Name())
	}
	return names, nil
}

// ForImage finds the flavor of a built image from its file name, e.g.
// images/claude-sandbox.ext4 is claude-sandbox.
func ForImage(image string, c *config.Config) (Flavor, error) {
	f, err := Get(strings.TrimSuffix(filepath.Base(image), ".ext4"), c)
	if err != nil {
		return Flavor{}, fmt.Errorf("%s: %w", image, err)
	}
	return f, nil
}

func claude(name, dir string, c *config.Config) Flavor {
	f := Flavor{
		Name:      name,
		Dir:       dir,
		Settings:  filepath.Join(dir, config.FlavorFile),
		User:      "claude",
		StateDir:  "/home/claude/.claude-data",
		AWSConfig: "/home/claude/.aws/config",
		Agent:     []string{"claude"},
		Continue:  []string{"--continue"},
		Resume:    "--resume",
		// The image's entrypoint is expected to merge ~/.host-claude/* into the state dir.
		HostFiles: []HostFile{
			{filepath.Join(c.HostClaudeDir, "CLAUDE.md"), "/home/claude/.host-claude/CLAUDE.md"},
			{filepath.Join(c.HostClaudeDir, "settings.json"), "/home/claude/.host-claude/settings.json"},
			{filepath.Join(c.HostClaudeDir, "settings.local.json"), "/home/claude/.host-claude/settings.local.json"},
			{c.P10kFile, "/home/claude/.p10k.zsh"},
		},
	}
	// Without [vertex] or [bedrock], no provider env: Claude Code then uses its own login.
	if v := c.Vertex; v != nil {
		f.Env = []string{"CLAUDE_CODE_USE_VERTEX=1", "ANTHROPIC_VERTEX_PROJECT_ID=" + v.ProjectID, "CLOUD_ML_REGION=" + v.Region}
	}
	if b := c.Bedrock; b != nil {
		f.Env = append(bedrockEnv(b), "CLAUDE_CODE_USE_BEDROCK=1",
			// No update checks, telemetry or error reports: with Bedrock, nothing
			// needs Anthropic's servers, and the disk is fresh every start anyway.
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
		ms := b.Models
		for _, m := range []struct{ name, id string }{{"OPUS", ms.Opus}, {"SONNET", ms.Sonnet}, {"HAIKU", ms.Haiku}} {
			if m.id != "" {
				f.Env = append(f.Env, "ANTHROPIC_DEFAULT_"+m.name+"_MODEL="+m.id)
			}
		}
		// A slot name or an id: Claude Code takes both, and resolves a slot with the ids above.
		if ms.Start != "" {
			f.Env = append(f.Env, "ANTHROPIC_MODEL="+ms.Start)
		}
	}
	return f
}

// bedrockEnv is what both agents' AWS SDKs read for Bedrock: the region, and
// in role mode the guest profile isolagent writes for that [aws] account
// (creds.AWSConfig names one after each account's id and alias). The API key
// isn't here: it's a credential, and the guest only gets a placeholder for it.
func bedrockEnv(b *config.Bedrock) []string {
	env := []string{"AWS_REGION=" + b.Region}
	if b.Account != "" {
		env = append(env, "AWS_PROFILE="+b.Account)
	}
	return env
}

// opencodeBedrock is opencode's inline config for Bedrock (OPENCODE_CONFIG_CONTENT,
// which wins over a project's own opencode.json): Bedrock as the only provider,
// the pinned models, and no update checks. opencode has no switch like
// CLAUDE_CODE_USE_BEDROCK; the model picks the provider.
func opencodeBedrock(b *config.Bedrock) string {
	cfg := map[string]any{"enabled_providers": []string{"amazon-bedrock"}, "autoupdate": false}
	if m := opencodeModel(b); m != "" {
		cfg["model"] = "amazon-bedrock/" + m
	}
	if b.Models.Haiku != "" {
		cfg["small_model"] = "amazon-bedrock/" + b.Models.Haiku
	}
	out, _ := json.Marshal(cfg) // maps of strings, bools and string slices always marshal
	return string(out)
}

// opencodeModel is the model id opencode starts on, or "" to let /models pick:
// [bedrock.models] opencode when set, else start. opencode doesn't know
// Claude Code's slots, so a slot name becomes that slot's id. With neither
// set, like Claude Code: opus when it has an id, else sonnet.
func opencodeModel(b *config.Bedrock) string {
	ms := b.Models
	slots := map[string]string{"opus": ms.Opus, "sonnet": ms.Sonnet, "haiku": ms.Haiku}
	model := cmp.Or(ms.Opencode, ms.Start)
	if model == "" {
		return cmp.Or(ms.Opus, ms.Sonnet)
	}
	if id, slot := slots[model]; slot {
		return id // "" when that slot has no id
	}
	return model
}

func opencode(name, dir string, c *config.Config) Flavor {
	f := Flavor{
		Name:      name,
		Dir:       dir,
		Settings:  filepath.Join(dir, config.FlavorFile),
		User:      "opencode",
		StateDir:  "/home/opencode/.local/share/opencode",
		AWSConfig: "/home/opencode/.aws/config",
		Agent:     []string{"opencode"},
		Continue:  []string{"-c"},
		Resume:    "-s",
		// opencode keeps sessions, and logins made with /connect, in one SQLite file.
		DB: &DB{File: "opencode.db", Env: "OPENCODE_DB"},
		// The image's entrypoint is expected to build opencode's AGENTS.md from CLAUDE.md.
		HostFiles: []HostFile{
			{filepath.Join(c.HostClaudeDir, "CLAUDE.md"), "/home/opencode/.host-claude/CLAUDE.md"},
			{c.P10kFile, "/home/opencode/.p10k.zsh"},
		},
	}
	if v := c.Vertex; v != nil {
		f.Env = []string{"GOOGLE_CLOUD_PROJECT=" + v.ProjectID, "GOOGLE_VERTEX_PROJECT=" + v.ProjectID,
			"ANTHROPIC_VERTEX_PROJECT_ID=" + v.ProjectID, "GOOGLE_VERTEX_LOCATION=" + v.Region, "VERTEX_LOCATION=" + v.Region}
	}
	if b := c.Bedrock; b != nil {
		f.Env = append(bedrockEnv(b), "OPENCODE_CONFIG_CONTENT="+opencodeBedrock(b))
	}
	return f
}

// neutral is an agent-neutral flavor: the image's user is agent, and there's
// no agent of its own and no flavor-wide state folder. Its agent, if any, is
// one of its kits, and each kit keeps its own state (WithKits).
func neutral(name, dir string, c *config.Config) Flavor {
	return Flavor{
		Name:      name,
		Dir:       dir,
		Settings:  filepath.Join(dir, config.FlavorFile),
		User:      "agent",
		AWSConfig: "/home/agent/.aws/config",
		HostFiles: []HostFile{{c.P10kFile, "/home/agent/.p10k.zsh"}},
	}
}

// cursor runs the Cursor CLI. It has no Vertex or Bedrock mode: models go
// through Cursor's backend, on a cursor-agent login (kept in StateDir) or
// CURSOR_API_KEY, which the gate injects (creds.injectable).
func cursor(name, dir string, c *config.Config) Flavor {
	return Flavor{
		Name:      name,
		Dir:       dir,
		Settings:  filepath.Join(dir, config.FlavorFile),
		User:      "cursor",
		StateDir:  "/home/cursor/.cursor",
		AWSConfig: "/home/cursor/.aws/config",
		Agent:     []string{"cursor-agent"},
		Continue:  []string{"--continue"},
		Resume:    "--resume",
		HostFiles: []HostFile{{c.P10kFile, "/home/cursor/.p10k.zsh"}},
	}
}
