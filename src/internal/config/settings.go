package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// isolagent reads a settings file at two levels, with the same keys. In a
// flavor directory FlavorFile holds what every sandbox of that flavor gets:
// the egress rules, extra Mac ports, setup commands. It's visible, since it's
// the file you edit. In a project directory ProjectFile adds to that
// project's sandbox; a dotfile, like other per-repository tool settings.
const (
	FlavorFile  = "isolagent.toml"
	ProjectFile = ".isolagent.toml"
)

// Settings is the content of a settings file. A flavor's file is yours, and
// the gate re-reads its allow list while sandboxes run. A project's file is
// read once, on the Mac, when the sandbox starts, and only after you approve
// it: the agent can write the project directory, so an edit from inside
// takes effect only on the next start, and only if you say yes.
type Settings struct {
	Allow       []string `toml:"allow"`        // egress rules: example.com, .example.com (and subdomains), !host (deny)
	TunnelPorts []int    `toml:"tunnel_ports"` // Mac ports the sandbox may reach, on top of the config's
	Setup       []string `toml:"setup"`        // shell commands run as the image user in /work before the agent
	ReadOnly    []string `toml:"read_only"`    // host folders shared read-only, at the same path in the sandbox
	Flavor      string   `toml:"flavor"`       // a project's own flavor: a folder in the project, like .isolagent/claude-dev
	ModelAccess string   `toml:"model_access"` // subscription, bedrock or vertex, one configured in config.toml
	// The VM's size, in a flavor's file only: 0 leaves config.toml's. A
	// project's file can't set them, since the agent writes it.
	CPUs      uint   `toml:"cpus"`
	MemoryMiB uint64 `toml:"memory_mib"`
	// Kits, in a flavor's file only: kits/<name>/ folders next to the
	// flavor, built into its image after its own Dockerfile.
	Kits []string `toml:"kits"`
	// Env, in a kit's file only: NAME=value pairs the agent's sessions get.
	Env []string `toml:"env"`
	// State, in a kit's file only: a folder in the image user's home, like
	// .config/glab, kept on the Mac across runs. StatePerSandbox gives each
	// sandbox its own instead of one for the flavor (a SQLite file can't be
	// shared by two VMs).
	State           string `toml:"state"`
	StatePerSandbox bool   `toml:"state_per_sandbox"`
	// agent is a string in a flavor's file (AgentKit) and a table in a kit's
	// (KitAgent): decoded by type in ParseSettings.
	Agent toml.Primitive `toml:"agent"`
	// AgentKit, in a flavor's file only: the agent kit run starts, one of
	// its kits that has [agent].
	AgentKit string `toml:"-"`
	// KitAgent, in a kit's file only: how run starts the kit when a flavor
	// picks it with agent.
	KitAgent *KitAgent `toml:"-"`
	// Bedrock holds only [bedrock.models]: which models, over config.toml's.
	// The region and key stay in config.toml, so the file can't send the key
	// anywhere new; an unknown key such as bedrock.region is an error.
	Bedrock *SettingsBedrock `toml:"bedrock"`
	// Raw is the file as read, which is what the user approves.
	Raw []byte `toml:"-"`
}

// KitAgent is a kit's [agent] table: what run starts, and what it adds to
// continue the newest session (run -c) or resume one (run -s <id>).
type KitAgent struct {
	Command  []string `toml:"command" json:"command"`
	Continue []string `toml:"continue" json:"continue,omitempty"`
	Resume   string   `toml:"resume" json:"resume,omitempty"`
}

// SettingsBedrock is a settings file's [bedrock] table.
type SettingsBedrock struct {
	Models BedrockModels `toml:"models"`
}

// LoadSettings reads the settings file at path. No file means nil and no error.
func LoadSettings(path string) (*Settings, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseSettings(path, raw)
}

// AllowRules reads only the allow list of the settings file at path, for the
// egress gate, which re-reads a flavor's file when it changes. Unlike
// LoadSettings, a missing file is an error (fs.ErrNotExist).
func AllowRules(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := ParseSettings(path, raw)
	if err != nil {
		return nil, err
	}
	return s.Allow, nil
}

// ParseSettings parses raw, the content of the settings file at path (for messages).
func ParseSettings(path string, raw []byte) (*Settings, error) {
	s := &Settings{Raw: raw}
	md, err := toml.Decode(string(raw), s)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var badFlavor error
	if s.Flavor != "" && !filepath.IsLocal(s.Flavor) {
		badFlavor = fmt.Errorf("flavor %q: name a folder inside the project, like .isolagent/claude-dev", s.Flavor)
	}
	var badModel error
	if s.ModelAccess != "" {
		badModel = CheckModelAccess(s.ModelAccess)
	}
	// A key that's set to 0 is a mistake, not "the default".
	var badCPUs, badMem error
	if md.IsDefined("cpus") {
		badCPUs = checkCPUs(s.CPUs)
	}
	if md.IsDefined("memory_mib") {
		badMem = checkMemory(s.MemoryMiB)
	}
	if s.Bedrock != nil {
		badModel = errors.Join(badModel, s.Bedrock.Models.check())
	}
	badAgent := decodeAgent(md, s)
	var badState error
	if s.State != "" && (!filepath.IsLocal(s.State) || filepath.Clean(s.State) == ".") {
		badState = fmt.Errorf("state %q: name a folder inside the home folder, like .config/tool", s.State)
	}
	if err := errors.Join(badAgent, badState, unknownKeys(md), checkTunnelPorts(s.TunnelPorts), badFlavor, badModel, badCPUs, badMem, checkKitNames(s.Kits), checkEnv(s.Env)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// decodeAgent fills AgentKit or KitAgent from the agent key, by its type.
func decodeAgent(md toml.MetaData, s *Settings) error {
	if !md.IsDefined("agent") {
		return nil
	}
	switch md.Type("agent") {
	case "String":
		if err := md.PrimitiveDecode(s.Agent, &s.AgentKit); err != nil {
			return fmt.Errorf("agent: %w", err)
		}
		if !kitName.MatchString(s.AgentKit) {
			return fmt.Errorf("agent %q: name one of the flavor's kits", s.AgentKit)
		}
	case "Hash":
		s.KitAgent = &KitAgent{}
		if err := md.PrimitiveDecode(s.Agent, s.KitAgent); err != nil {
			return fmt.Errorf("[agent]: %w", err)
		}
		if len(s.KitAgent.Command) == 0 || s.KitAgent.Command[0] == "" {
			return errors.New("[agent]: command names the program run starts, e.g. command = [\"codex\"]")
		}
	default:
		return errors.New("agent: in a flavor's file, the name of an agent kit; in a kit's file, an [agent] table")
	}
	return nil
}

// KitsDir is the folder of a flavor's kits: kits/ next to the flavor, in
// flavors_dir.
func KitsDir(flavorDir string) string {
	return filepath.Join(filepath.Dir(flavorDir), "kits")
}

var kitName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func checkKitNames(names []string) error {
	seen := map[string]bool{}
	for _, n := range names {
		if !kitName.MatchString(n) {
			return fmt.Errorf("kits: %q: use lowercase letters, digits and single dashes", n)
		}
		if seen[n] {
			return fmt.Errorf("kits: %q is listed twice", n)
		}
		seen[n] = true
	}
	return nil
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func checkEnv(env []string) error {
	for _, e := range env {
		if k, _, ok := strings.Cut(e, "="); !ok || !varName.MatchString(k) {
			return fmt.Errorf("env: %q: use NAME=value", e)
		}
	}
	return nil
}

// LoadKit reads the isolagent.toml of the kit in dir; no file is a kit with
// no settings. Only allow, tunnel_ports, setup, env, state, state_per_sandbox
// and [agent] belong there.
func LoadKit(dir string) (*Settings, error) {
	path := filepath.Join(dir, FlavorFile)
	s, err := LoadSettings(path)
	if err != nil || s == nil {
		return &Settings{}, err
	}
	if len(s.Kits) > 0 || s.Flavor != "" || s.ModelAccess != "" || s.Bedrock != nil || len(s.ReadOnly) > 0 || s.CPUs != 0 || s.MemoryMiB != 0 || s.AgentKit != "" {
		return nil, fmt.Errorf("%s: a kit's file has only allow, tunnel_ports, setup, env, state, state_per_sandbox and [agent]", path)
	}
	if s.StatePerSandbox && s.State == "" {
		return nil, fmt.Errorf("%s: state_per_sandbox needs a state folder", path)
	}
	return s, nil
}
