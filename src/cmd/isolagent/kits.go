package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/image"
)

// kitManifest is a kit as built into an image, with its settings as they
// were then. It's kept next to the image in <image>.kits.json, since the host
// can't read image.json without mounting the image: a sandbox gets the rules
// of the kits its image has, not of an unbuilt edit.
type kitManifest struct {
	Name        string   `json:"name"`
	SHA256      string   `json:"sha256"`
	Allow       []string `json:"allow,omitempty"`
	TunnelPorts []int    `json:"tunnel_ports,omitempty"`
	Setup       []string `json:"setup,omitempty"`
	Env         []string `json:"env,omitempty"`
	// State and StatePerSandbox: the kit's state folder in the user's home.
	State           string           `json:"state,omitempty"`
	StatePerSandbox bool             `json:"state_per_sandbox,omitempty"`
	Agent           *config.KitAgent `json:"agent,omitempty"` // an agent kit's [agent]
}

func kitsFile(img string) string { return img + ".kits.json" }

// snapshotKits copies each named kit from kitsDir into tmp and reads its
// settings. The build reads the copies, so the digest is of what's built.
func snapshotKits(kitsDir string, names []string, tmp string) ([]image.Kit, []kitManifest, error) {
	var kits []image.Kit
	var man []kitManifest
	for _, n := range names {
		src := filepath.Join(kitsDir, n)
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			return nil, nil, fmt.Errorf("kit %s: no folder %s", n, src)
		}
		dst := filepath.Join(tmp, n)
		digest, _, err := flavor.Snapshot(src, dst)
		if err != nil {
			return nil, nil, fmt.Errorf("kit %s: %w", n, err)
		}
		s, err := config.LoadKit(dst)
		if err != nil {
			return nil, nil, fmt.Errorf("kit %s: %w", n, err)
		}
		if _, err := egress.NewPolicy(s.Allow, filepath.Join(src, config.FlavorFile)); err != nil {
			return nil, nil, fmt.Errorf("kit %s: %w", n, err)
		}
		kits = append(kits, image.Kit{Name: n, Dir: dst, SHA256: digest, State: s.State})
		man = append(man, kitManifest{Name: n, SHA256: digest, Allow: s.Allow, TunnelPorts: s.TunnelPorts, Setup: s.Setup, Env: s.Env,
			State: s.State, StatePerSandbox: s.StatePerSandbox, Agent: s.KitAgent})
	}
	return kits, man, nil
}

// writeKits records the kits built into img. Without kits it removes an
// older record, so an image rebuilt without them doesn't keep their rules.
func writeKits(img string, man []kitManifest) error {
	if len(man) == 0 {
		if err := os.Remove(kitsFile(img)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(kitsFile(img), append(data, '\n'), 0o644) // #nosec G306 -- kit names, hosts and commands, not secrets
}

// readKits reads the kits built into img. An image built without kits, or
// before them, has no record: no kits.
func readKits(img string) ([]kitManifest, error) {
	data, err := os.ReadFile(kitsFile(img))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var man []kitManifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, fmt.Errorf("%s: %w", kitsFile(img), err)
	}
	return man, nil
}

// staleKits says how the image's kits differ from the ones the flavor lists
// now in kitsDir, or "" when they're the same.
func staleKits(man []kitManifest, listed []string, kitsDir string) string {
	var built []string
	for _, k := range man {
		built = append(built, k.Name)
	}
	if !slices.Equal(built, listed) {
		return fmt.Sprintf("the flavor lists the kits %q, its image was built with %q", listed, built)
	}
	if len(man) == 0 {
		return ""
	}
	// shortcut: hashes by copying each kit to a temp dir; fine for small kits, add a hash-only walk if they grow.
	tmp, err := os.MkdirTemp("", "isolagent-kits-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	for _, k := range man {
		if digest, _, err := flavor.Snapshot(filepath.Join(kitsDir, k.Name), filepath.Join(tmp, k.Name)); err != nil || digest != k.SHA256 {
			return fmt.Sprintf("the kit %s changed since the image was built", k.Name)
		}
	}
	return ""
}

// checkKitKeys refuses the keys a settings file can't have: env, state,
// state_per_sandbox and [agent] belong in a kit's file, and kits and agent
// only in one of your flavors' (not in a project's file or its own flavor,
// which the agent can write, and whose snapshot wouldn't cover the kits'
// files).
func checkKitKeys(file string, s *config.Settings, kitsOK bool) error {
	switch {
	case s == nil:
	case len(s.Env) > 0:
		return fmt.Errorf("%s: env belongs in a kit's %s", file, config.FlavorFile)
	case s.State != "" || s.StatePerSandbox:
		return fmt.Errorf("%s: state belongs in a kit's %s", file, config.FlavorFile)
	case s.KitAgent != nil:
		return fmt.Errorf("%s: an [agent] table belongs in a kit's %s; a flavor picks an agent kit with agent = \"<kit>\"", file, config.FlavorFile)
	case (len(s.Kits) > 0 || s.AgentKit != "") && !kitsOK:
		return fmt.Errorf("%s: kits and agent belong in one of your flavors' %s, not in a project", file, config.FlavorFile)
	case s.AgentKit != "" && !slices.Contains(s.Kits, s.AgentKit):
		return fmt.Errorf("%s: agent = %q isn't one of its kits", file, s.AgentKit)
	}
	return nil
}

// checkAgentKit checks, at build time, that the flavor's agent key names a
// kit with an [agent] table.
func checkAgentKit(file string, s *config.Settings, man []kitManifest) error {
	if s == nil || s.AgentKit == "" {
		return nil
	}
	for _, k := range man {
		if k.Name == s.AgentKit && k.Agent != nil {
			return nil
		}
	}
	return fmt.Errorf("%s: agent = %q, but that kit has no [agent] table in its %s", file, s.AgentKit, config.FlavorFile)
}

// withKits is f with the kits built into img (its <img>.kits.json), and the
// agent kit its flavor file picks: their state folders, model env, host files
// and the command run starts.
func withKits(f flavor.Flavor, img string, cfg *config.Config) (flavor.Flavor, error) {
	man, err := readKits(img)
	if err != nil {
		return f, err
	}
	s, err := config.LoadSettings(f.Settings)
	if err != nil {
		return f, err
	}
	agent := ""
	if s != nil {
		agent = s.AgentKit
	}
	if len(man) == 0 && agent == "" {
		return f, nil
	}
	kits := make([]flavor.Kit, len(man))
	for i, k := range man {
		kits[i] = flavor.Kit{Name: k.Name, State: k.State, StatePerSandbox: k.StatePerSandbox, Agent: k.Agent}
	}
	return f.WithKits(kits, agent, cfg)
}

// kitRules, kitPorts, kitSetup and kitEnv gather what the image's kits add,
// in their listed order.
func kitRules(man []kitManifest) (r []string) {
	for _, k := range man {
		r = append(r, k.Allow...)
	}
	return r
}

func kitPorts(man []kitManifest) (p []int) {
	for _, k := range man {
		p = append(p, k.TunnelPorts...)
	}
	return p
}

func kitSetup(man []kitManifest) (s []string) {
	for _, k := range man {
		s = append(s, k.Setup...)
	}
	return s
}

func kitEnv(man []kitManifest) (e []string) {
	for _, k := range man {
		e = append(e, k.Env...)
	}
	return e
}
