package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
	// Raw is the file as read, which is what the user approves.
	Raw []byte `toml:"-"`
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
	var badSize error
	if md.IsDefined("cpus") || md.IsDefined("memory_mib") {
		cpus, mem := s.CPUs, s.MemoryMiB
		if !md.IsDefined("cpus") {
			cpus = 1
		}
		if !md.IsDefined("memory_mib") {
			mem = minMemoryMiB
		}
		badSize = checkVMSize(cpus, mem)
	}
	if err := errors.Join(unknownKeys(md), checkTunnelPorts(s.TunnelPorts), badFlavor, badModel, badSize); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}
