// Package config reads isolagent's settings, config.toml (see Path).
package config

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

// Config holds every setting; all keys but flavors_dir are optional.
type Config struct {
	// FlavorsDir holds the flavor directories (claude-sandbox/, opencode-sandbox/),
	// each with its Dockerfile and isolagent.toml. Required:
	// isolagent ships no flavors.
	FlavorsDir    string `toml:"flavors_dir"`
	HostClaudeDir string `toml:"host_claude_dir"` // CLAUDE.md and settings mirrored into the sandbox
	P10kFile      string `toml:"p10k_file"`
	CPUs          uint   `toml:"cpus"`
	MemoryMiB     uint64 `toml:"memory_mib"`
	// TunnelPorts are Mac localhost ports reachable in the guest as proxy:<port>
	// (typically SSM port forwards); no other Mac port is.
	TunnelPorts []int `toml:"tunnel_ports"`
	// Vertex, when set, makes Claude Code use Vertex AI. Without it, Claude
	// Code uses its own login (/login, CLAUDE_CODE_OAUTH_TOKEN, or ANTHROPIC_API_KEY).
	Vertex *Vertex `toml:"vertex"`
	// AWS, when set, gives the sandbox temporary credentials for each account,
	// from assuming RoleName on the Mac with Profile.
	AWS *AWS `toml:"aws"`
	// Bedrock, when set, makes the agent use Amazon Bedrock instead of its
	// own login (see ModelAccess for which sandboxes).
	Bedrock *Bedrock `toml:"bedrock"`
	// ModelAccess is how sandboxes reach their model by default: subscription
	// (the agent's own login), bedrock or vertex. A flavor's or project's
	// settings can pick another configured one. Empty: the one configured,
	// else subscription. See DefaultModelAccess and WithModelAccess.
	ModelAccess string `toml:"model_access"`
	// Secrets says where a host secret comes from instead of its env var or
	// keychain item, by the env var it fills: a secret manager's CLI.
	Secrets map[string]Secret `toml:"secrets"`
	// Inject declares more credentials the egress gate adds on the way out,
	// by env var: for a tool in the image with its own API (an agent plugin,
	// an MCP server). The guest gets a placeholder in that variable.
	Inject map[string]Inject `toml:"inject"`
}

// Inject is one [inject] entry: the hosts the credential belongs to, exact
// names or .domain (with subdomains). The value is read from the env var,
// else the keychain item named after it in lower case with dashes
// (creds.ItemName), else [secrets]. The hosts still need an allow rule.
type Inject struct {
	Hosts []string `toml:"hosts"`
}

// Secret is one [secrets] entry: Command, run on the host, prints the value;
// Ref is shorthand for a 1Password reference (op://…), read with op read.
// Exactly one of the two; after Load, Command is set either way.
type Secret struct {
	Command []string `toml:"command"`
	Ref     string   `toml:"ref"`
}

// SecretNames are the env vars [secrets] can fill: the host secrets
// isolagent reads (creds.Collect, creds.BedrockKey).
var SecretNames = []string{"GH_TOKEN", "LINEAR_API_KEY", "CURSOR_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "AWS_BEARER_TOKEN_BEDROCK"}

// SecretCommands is [secrets] as the command for each env var.
func (c *Config) SecretCommands() map[string][]string {
	out := make(map[string][]string, len(c.Secrets))
	for name, s := range c.Secrets {
		out[name] = s.Command
	}
	return out
}

// Bedrock is the [bedrock] table. Account picks the mode: with it, role
// credentials for that [aws] account; without it, a Bedrock API key that the
// egress gate adds on the way out.
type Bedrock struct {
	Region  string        `toml:"region"`  // required: it decides where requests go and which models exist
	Account string        `toml:"account"` // an [aws] account id or alias; empty for API-key mode
	Models  BedrockModels `toml:"models"`  // optional: which Bedrock ids the agents use
}

// BedrockModels is [bedrock.models]. Claude Code works with three model
// slots, opus, sonnet and haiku (background work runs on haiku when that slot
// has an id; on Bedrock without one, Claude Code uses sonnet for it, since
// Haiku may not be enabled). On Bedrock each slot needs an explicit id, an
// inference profile like us.anthropic.claude-haiku-5-5, because the defaults may not exist in
// your region or account. Opus, Sonnet and Haiku say what each slot means;
// Start says which slot (or id) the agent starts on. opencode has no slots:
// it starts on Start resolved through the slots, or on Opencode when set,
// since it can run any Bedrock model, and uses Haiku as its small model.
type BedrockModels struct {
	Start    string `toml:"start"` // a slot name (opus, sonnet, haiku) or a model id; unset: the agent's default
	Opus     string `toml:"opus"`  // the id behind each slot
	Sonnet   string `toml:"sonnet"`
	Haiku    string `toml:"haiku"`    // also opencode's small model
	Opencode string `toml:"opencode"` // opencode's main model when it differs from Start: a slot or an id
}

// AWS is the [aws] table.
type AWS struct {
	Profile  string   `toml:"profile"` // the Mac profile used to assume the role (e.g. an SSO profile)
	Region   string   `toml:"region"`
	RoleName string   `toml:"role_name"` // the same role in every account
	Accounts []string `toml:"accounts"`  // "id:alias" or "id"; the first is the default profile
}

// Vertex is the [vertex] table.
type Vertex struct {
	ProjectID string `toml:"project_id"`
	Region    string `toml:"region"`
}

// Path is where the config file lives: ~/.config/isolagent/config.toml, or
// in $XDG_CONFIG_HOME when it is set. On Linux isolagent's other files
// (os.UserConfigDir) are there too, so one install stays in one folder; on
// macOS they follow DataBase.
//
// $ISOLAGENT_CONFIG names another config.toml instead, for a setup kept apart
// from your own: a program driving isolagent, a team's flavors in a repo, a
// test. Its images, state, sandboxes and approvals are its own (Namespace).
func Path(home string) string {
	if p := separatePath(); p != "" {
		return p
	}
	dir := filepath.Join(home, ".config")
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		dir = x
	}
	return filepath.Join(dir, "isolagent", "config.toml")
}

// DataBase is the folder that holds isolagent/ with images, agent state,
// sandboxes, approvals and the credential CA: os.UserConfigDir, except on
// macOS with $XDG_DATA_HOME set, for those who keep ~/Library for apps.
func DataBase() (string, error) {
	if x := os.Getenv("XDG_DATA_HOME"); runtime.GOOS == "darwin" && filepath.IsAbs(x) {
		return x, nil
	}
	return os.UserConfigDir()
}

// EnvConfig names a config.toml to use instead of your own.
const EnvConfig = "ISOLAGENT_CONFIG"

// separatePath is $ISOLAGENT_CONFIG made absolute, or "" when it isn't set.
func separatePath() string {
	p := os.Getenv(EnvConfig)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

// Namespace is "" for your own config, and for one named by $ISOLAGENT_CONFIG
// a short digest of its absolute path: that config's images, state,
// sandboxes and approvals live apart under it, so two configs with a flavor
// of the same name never share an image or a login.
func Namespace() string {
	p := separatePath()
	if p == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:])[:12]
}

// Load reads the config file at path, filling in defaults. A missing file
// reads as empty, which fails for want of flavors_dir; a key isolagent
// doesn't know is an error, so a typo can't be silently ignored.
func Load(path, home string) (*Config, error) {
	c := &Config{}
	md, err := toml.DecodeFile(path, c)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err == nil {
		if err := unknownKeys(md); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := c.fill(home, Base(path)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// fill applies defaults, expands ~ (and relative paths from base, if
// that's set), and checks values.
func (c *Config) fill(home, base string) error {
	if c.FlavorsDir == "" {
		return errors.New("flavors_dir isn't set: point it at your flavor directories (doc/getting-started.md)")
	}
	defaults := []struct {
		field *string
		value string
	}{
		{&c.FlavorsDir, ""}, // required, checked above; listed for ~ expansion
		{&c.HostClaudeDir, "~/.claude"},
		{&c.P10kFile, "~/.p10k.zsh"},
	}
	for _, d := range defaults {
		if *d.field == "" {
			*d.field = d.value
		}
		p, err := ResolvePath(*d.field, home, base)
		if err != nil {
			return err
		}
		*d.field = p
	}
	if c.CPUs == 0 {
		c.CPUs = 4
	}
	if c.MemoryMiB == 0 {
		c.MemoryMiB = 4096
	}
	if c.TunnelPorts == nil {
		c.TunnelPorts = []int{55432, 63799, 44443, 8080} // typical SSM port forwards (databases, caches)
	}
	if err := checkTunnelPorts(c.TunnelPorts); err != nil {
		return err
	}
	if err := CheckVMSize(c.CPUs, c.MemoryMiB); err != nil {
		return err
	}
	if a := c.AWS; a != nil {
		if len(a.Accounts) == 0 {
			return errors.New("[aws] needs accounts, like [\"111111111111:prod\"]")
		}
		if a.Profile == "" {
			a.Profile = "default"
		}
		if a.Region == "" {
			a.Region = "us-east-1"
		}
		if a.RoleName == "" {
			a.RoleName = "sandbox-readonly-role"
		}
	}
	if c.Vertex != nil {
		if c.Vertex.ProjectID == "" {
			return errors.New("[vertex] needs project_id")
		}
		if c.Vertex.Region == "" {
			c.Vertex.Region = "global"
		}
	}
	if c.Bedrock != nil {
		if err := c.checkBedrock(); err != nil {
			return fmt.Errorf("[bedrock]: %w", err)
		}
	}
	if err := c.checkModelAccess(); err != nil {
		return err
	}
	if err := c.checkInject(); err != nil {
		return err
	}
	return c.checkSecrets()
}

// envName is what an [inject] key may be: an environment variable name.
var envName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// checkInject checks [inject]: a new env var name, and at least one host,
// each a name the gate's rules would take (example.com or .example.com),
// normalized to lower case. They become the CA's name constraints, so
// nothing else may get through.
func (c *Config) checkInject() error {
	for name, in := range c.Inject {
		switch {
		case !envName.MatchString(name):
			return fmt.Errorf("[inject] %s: not an environment variable name (upper-case letters, digits and _)", name)
		case slices.Contains(SecretNames, name):
			return fmt.Errorf("[inject] %s: isolagent reads this one itself", name)
		case len(in.Hosts) == 0:
			return fmt.Errorf("[inject] %s: needs hosts, the ones the credential belongs to", name)
		}
		for i, h := range in.Hosts {
			h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
			if !validHost(strings.TrimPrefix(h, ".")) {
				return fmt.Errorf("[inject] %s: %q is not a host name (use example.com or .example.com)", name, in.Hosts[i])
			}
			in.Hosts[i] = h
		}
	}
	return nil
}

// validHost accepts host names: letters, digits, hyphens and inner dots.
func validHost(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// checkSecrets checks [secrets] and turns each ref into its command.
func (c *Config) checkSecrets() error {
	for name, s := range c.Secrets {
		_, injected := c.Inject[name]
		switch {
		case !slices.Contains(SecretNames, name) && !injected:
			return fmt.Errorf("[secrets] %s: not a secret isolagent reads (%s, or an [inject] name)", name, strings.Join(SecretNames, ", "))
		case (len(s.Command) > 0) == (s.Ref != ""):
			return fmt.Errorf("[secrets] %s: set exactly one of command and ref", name)
		case s.Ref != "" && !strings.HasPrefix(s.Ref, "op://"):
			return fmt.Errorf("[secrets] %s: ref %q: only 1Password's op:// refs; for other managers, use command", name, s.Ref)
		case s.Ref != "":
			s.Command = []string{"op", "read", s.Ref}
		case s.Command[0] == "":
			return fmt.Errorf("[secrets] %s: command needs a program to run", name)
		}
		c.Secrets[name] = s
	}
	return nil
}

// Model access choices, for model_access.
const (
	Subscription = "subscription"
	UseBedrock   = "bedrock"
	UseVertex    = "vertex"
)

// CheckModelAccess says whether m is a model_access value.
func CheckModelAccess(m string) error {
	switch m {
	case Subscription, UseBedrock, UseVertex:
		return nil
	}
	return fmt.Errorf("model_access %q: use subscription, bedrock or vertex", m)
}

// checkModelAccess checks config.toml's model_access: a known choice that is
// configured, and set when both [bedrock] and [vertex] are, since then
// neither is the obvious default.
func (c *Config) checkModelAccess() error {
	if c.ModelAccess == "" {
		if c.Bedrock != nil && c.Vertex != nil {
			return errors.New(`with both [bedrock] and [vertex], set model_access to the default ("subscription", "bedrock" or "vertex")`)
		}
		return nil
	}
	if err := CheckModelAccess(c.ModelAccess); err != nil {
		return err
	}
	_, err := c.WithModelAccess(c.ModelAccess)
	return err
}

// DefaultModelAccess is the model access for a sandbox whose flavor and
// project don't pick one: model_access, else the provider configured (as
// before model_access existed), else subscription.
func (c *Config) DefaultModelAccess() string {
	switch {
	case c.ModelAccess != "":
		return c.ModelAccess
	case c.Bedrock != nil:
		return UseBedrock
	case c.Vertex != nil:
		return UseVertex
	}
	return Subscription
}

// WithModelAccess is a copy of c for a sandbox that uses m: only m's table
// of [bedrock] and [vertex] is kept, so everything that reads them (the
// gate's rules, the Bedrock key, the credential endpoint, the agent's env)
// follows the choice. m must be configured. [aws] is kept either way.
func (c *Config) WithModelAccess(m string) (*Config, error) {
	if err := CheckModelAccess(m); err != nil {
		return nil, err
	}
	out := *c
	out.Bedrock, out.Vertex = nil, nil
	switch m {
	case UseBedrock:
		if c.Bedrock == nil {
			return nil, errors.New("model_access = \"bedrock\", but config.toml has no [bedrock]")
		}
		out.Bedrock = c.Bedrock
	case UseVertex:
		if c.Vertex == nil {
			return nil, errors.New("model_access = \"vertex\", but config.toml has no [vertex]")
		}
		out.Vertex = c.Vertex
	}
	return &out, nil
}

// awsRegion is what an AWS region looks like. The region becomes part of host
// names (the gate's rules and, with an API key, its CA's name constraints), so
// nothing else may get through.
var awsRegion = regexp.MustCompile(`^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`)

func (c *Config) checkBedrock() error {
	b := c.Bedrock
	if b.Region == "" {
		return errors.New(`needs region, like "eu-north-1"`)
	}
	if !awsRegion.MatchString(b.Region) {
		return fmt.Errorf("region %q: not an AWS region", b.Region)
	}
	if b.Account != "" && !c.awsAccount(b.Account) {
		return fmt.Errorf("account %q isn't one of [aws] accounts (by id or alias)", b.Account)
	}
	return b.Models.check()
}

// check makes sure each id is one token: they end up in the agent's env.
func (ms BedrockModels) check() error {
	for _, m := range []struct{ key, value string }{{"start", ms.Start}, {"opus", ms.Opus}, {"sonnet", ms.Sonnet}, {"haiku", ms.Haiku}, {"opencode", ms.Opencode}} {
		if strings.ContainsFunc(m.value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return fmt.Errorf("models.%s = %q: a model id has no spaces or control characters", m.key, m.value)
		}
	}
	return nil
}

// Over is ms with each slot of top that is set in its place.
func (ms BedrockModels) Over(top BedrockModels) BedrockModels {
	return BedrockModels{
		Start:    cmp.Or(top.Start, ms.Start),
		Opus:     cmp.Or(top.Opus, ms.Opus),
		Sonnet:   cmp.Or(top.Sonnet, ms.Sonnet),
		Haiku:    cmp.Or(top.Haiku, ms.Haiku),
		Opencode: cmp.Or(top.Opencode, ms.Opencode),
	}
}

// awsAccount reports whether name is the id or alias of an [aws] account
// ("id:alias" or "id"). creds.ParseAccounts checks their format.
func (c *Config) awsAccount(name string) bool {
	if c.AWS == nil {
		return false
	}
	for _, e := range c.AWS.Accounts {
		id, alias, _ := strings.Cut(e, ":")
		if name == id || (alias != "" && name == alias) {
			return true
		}
	}
	return false
}

// unknownKeys makes keys isolagent doesn't know an error, so a typo can't be silently ignored.
func unknownKeys(md toml.MetaData) error {
	unknown := md.Undecoded()
	if len(unknown) == 0 {
		return nil
	}
	var keys []string
	for _, k := range unknown {
		keys = append(keys, k.String())
	}
	sort.Strings(keys)
	return fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
}

func checkTunnelPorts(ports []int) error {
	for _, p := range ports {
		if p < 1 || p > 65535 || p == 3128 || p == 3129 || p == 8181 {
			return fmt.Errorf("tunnel_ports: %d isn't usable (1-65535, and not isolagent's own 3128, 3129 or 8181)", p)
		}
	}
	return nil
}

// ExpandPath turns ~/x into an absolute path under home; other paths must be
// absolute. It's the rule for every path in config.toml, so isolagent init
// checks --flavors-dir with it before writing one.
func ExpandPath(p, home string) (string, error) {
	return ResolvePath(p, home, "")
}

// Base is the folder relative paths in the config.toml at path are taken
// from: that file's own folder for one named by $ISOLAGENT_CONFIG, so a
// setup kept in a repository can say flavors_dir = "flavors". Your own
// config takes no relative paths: "".
func Base(path string) string {
	if p := separatePath(); p != "" && filepath.Clean(path) == p {
		return filepath.Dir(p)
	}
	return ""
}

// ResolvePath is ExpandPath, with a relative path taken from base, when
// base isn't "".
func ResolvePath(p, home, base string) (string, error) {
	if base != "" && p != "" && p != "~" && !strings.HasPrefix(p, "~/") && !filepath.IsAbs(p) {
		return filepath.Join(base, p), nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[1:]), nil
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q: use an absolute path or one starting with ~/", p)
	}
	return filepath.Clean(p), nil
}

// A VM's size is checked the same in config.toml, a flavor's file and the
// --cpus and --mem flags.
const (
	maxCPUs      = 64
	minMemoryMiB = 512
)

// CheckVMSize checks a VM's vCPUs and memory, wherever they came from.
func CheckVMSize(cpus uint, memoryMiB uint64) error {
	return errors.Join(checkCPUs(cpus), checkMemory(memoryMiB))
}

func checkCPUs(cpus uint) error {
	if cpus == 0 {
		return errors.New("cpus = 0: at least 1")
	}
	if cpus > maxCPUs {
		return fmt.Errorf("cpus = %d: too many", cpus)
	}
	return nil
}

func checkMemory(memoryMiB uint64) error {
	if memoryMiB < minMemoryMiB {
		return fmt.Errorf("memory_mib = %d: at least %d", memoryMiB, minMemoryMiB)
	}
	return nil
}
