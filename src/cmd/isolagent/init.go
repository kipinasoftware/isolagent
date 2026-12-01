package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
)

// configTemplate is the config.toml init writes: every key, all but the
// required one commented out, so the file documents itself. %s is flavors_dir.
const configTemplate = `# isolagent configuration: this machine and your accounts. Written by isolagent init.
# Every key but flavors_dir is optional; an unknown key is an error. Uncomment to change.
# What goes here and what goes in a flavor's isolagent.toml: README, "Configuration: which file holds what".

flavors_dir = %q      # one directory per flavor (Dockerfile, entrypoint.sh, isolagent.toml); required

# host_claude_dir = "~/.claude"       # CLAUDE.md, settings.json, settings.local.json mirrored into the sandbox
# p10k_file       = "~/.p10k.zsh"     # prompt theme mirrored into the agent's home
# cpus            = 4                 # vCPUs per VM (at most 64)
# memory_mib      = 4096              # memory per VM
# tunnel_ports    = [55432, 63799, 44443, 8080]   # host localhost ports reachable inside as proxy:<port>; not 3128, 3129, 8181

# Model access: [vertex] and [bedrock] say how to reach each; model_access picks the default, and a
# flavor's or project's settings can pick another. Unset: the one configured, else "subscription":
# Claude Code's own /login (or CLAUDE_CODE_OAUTH_TOKEN / ANTHROPIC_API_KEY from the environment, or the
# keychain / Secret Service item claude-code-oauth-token / anthropic-api-key). With both [vertex] and [bedrock], model_access is required.
# model_access = "subscription"      # subscription, bedrock or vertex

# [vertex]                            # Claude Code and opencode on Vertex AI, with this host's gcloud application-default login
# project_id = "my-gcp-project"       # required
# region     = "global"

# [aws]                               # temporary credentials per account, assumed on this host; see README, Credentials
# profile   = "my-sso-profile"        # host profile used to run assume-role
# region    = "us-east-1"
# role_name = "sandbox-readonly-role" # the same role name in every account
# accounts  = ["111111111111:prod", "222222222222:dev"]   # "id:alias" or "id"; the first is the sandbox's default profile

# [bedrock]                           # Claude on Amazon Bedrock; see README, Amazon Bedrock
# region  = "us-east-1"               # required
# account = "prod"                    # role mode: an [aws] account. Omit for API-key mode ($AWS_BEARER_TOKEN_BEDROCK, else the keychain / Secret Service item bedrock-api-key)

# [bedrock.models]                    # the inference profile id behind each of Claude Code's slots, and where to start
# start    = "opus"                   # a slot (opus, sonnet, haiku) or a model id
# opus     = "us.anthropic.claude-opus-5-5"
# sonnet   = "us.anthropic.claude-sonnet-5-5"
# haiku    = "us.anthropic.claude-haiku-5-5"   # background work (unset: Claude Code uses sonnet); also opencode's small model
# opencode = "us.openai.gpt-6.1-sol"  # opencode's main model when it differs from start (it runs any Bedrock model)

# [secrets]                           # a host secret from a secret manager instead of its env var or keychain item; see README, Credentials
# GH_TOKEN       = { command = ["vault", "kv", "get", "-field=token", "secret/github"] }   # any command that prints the value
# LINEAR_API_KEY = { ref = "op://Work/Linear/api-key" }                                   # 1Password, read with op read

# [inject]                            # a token of your own that the gate adds on the way out, for a plugin or MCP server in the image; see README, Credentials
# MY_API_KEY = { hosts = ["api.example.com"] }   # from $MY_API_KEY, else the keychain item my-api-key, else [secrets]; the sandbox gets a placeholder
`

// projectTemplate is the .isolagent.toml init --project writes.
const projectTemplate = `# Project settings for isolagent: what this repository's sandbox gets on top of its flavor.
# Read once when the sandbox starts, and only after you approve the file (the agent can edit it).
# Every key is optional; an unknown key is an error. Uncomment to use.

# allow = ["example.com", ".npmjs.org", "!gist.github.com"]   # extra egress rules: host, .domain (with subdomains), !host (deny)
# tunnel_ports = [5432]                                        # extra host localhost ports, reachable as proxy:<port>
# setup = ["npm ci", "uv sync"]                                # run in /work as the agent user before the agent starts, in order
# read_only = ["../shared-config", "~/git/data-repo"]          # host folders the agent can read but not change, at the same path inside
# flavor = ".isolagent/claude-dev"                            # the project's own flavor, a folder in the project; built and approved at run
# model_access = "bedrock"                                     # subscription, bedrock or vertex: one configured in config.toml
# [bedrock.models]                                             # with bedrock: models over config.toml's (region and key stay there)
# start = "opus"                                               # a slot (opus, sonnet, haiku) or an id; also opus, sonnet, haiku, opencode
`

// initCmd writes the files a first setup needs: the config, the flavors
// directory with the example flavors, or a project's settings file. It never
// overwrites: what exists is reported and left alone.
func initCmd(args []string) int {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	setUsage(fs)
	// A config of its own ($ISOLAGENT_CONFIG) gets its own flavors, next to it.
	defaultFlavors := "~/isolagent-flavors"
	if os.Getenv(config.EnvConfig) != "" {
		defaultFlavors = "flavors"
	}
	flavorsDir := fs.String("flavors-dir", defaultFlavors, "where the flavors go (written into config.toml); with $ISOLAGENT_CONFIG, relative to that file")
	project := fs.Bool("project", false, "write a .isolagent.toml for the project in dir (default: here) instead")
	_ = fs.Parse(args)
	home, err := os.UserHomeDir()
	if err != nil {
		log.Print(err)
		return 1
	}
	if *project {
		dir := "."
		if fs.NArg() > 0 {
			dir = fs.Arg(0)
		}
		return report(0, initProject(dir, os.Stdout))
	}
	return report(0, initHost(home, *flavorsDir, filepath.Join(repoRoot(), "examples"), os.Stdout))
}

// copyExample copies the example folder src to dst, unless dst exists.
func copyExample(src, dst, name string, out io.Writer) error {
	if _, err := os.Stat(dst); err == nil {
		fmt.Fprintf(out, "exists, left alone: %s\n", dst)
		return nil
	}
	if err := copyTree(src, dst); err != nil {
		return fmt.Errorf("copy %s: %w", name, err)
	}
	fmt.Fprintf(out, "wrote %s (from %s)\n", dst, name)
	return nil
}

// copyExamples copies each folder in src to dst, one by one (copyExample).
func copyExamples(src, dst, prefix string, out io.Writer) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := copyExample(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), prefix+e.Name(), out); err != nil {
				return err
			}
		}
	}
	return nil
}

// initHost writes config.toml and the flavors directory. examples is the
// repository's examples directory, whose flavors are copied.
func initHost(home, flavorsDir, examples string, out *os.File) error {
	// Checked with config's own rule before anything is written, so init
	// can't leave a config.toml that the next command refuses.
	cfgPath := config.Path(home)
	dir, err := config.ResolvePath(flavorsDir, home, config.Base(cfgPath))
	if err != nil {
		return fmt.Errorf("--flavors-dir %w", err)
	}
	if err := writeNew(cfgPath, fmt.Sprintf(configTemplate, flavorsDir), out); err != nil {
		return err
	}
	entries, err := os.ReadDir(examples)
	if err != nil {
		return fmt.Errorf("example flavors: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if e.Name() == flavor.KitsFolder {
			// Kit by kit, so a kits/ folder of your own still gets new example kits.
			if err := copyExamples(filepath.Join(examples, e.Name()), filepath.Join(dir, e.Name()), "examples/"+e.Name()+"/", out); err != nil {
				return err
			}
			continue
		}
		if err := copyExample(filepath.Join(examples, e.Name()), filepath.Join(dir, e.Name()), "examples/"+e.Name(), out); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, `
Next:
  1. edit %s: uncomment what you use. [vertex] and [bedrock] are for Claude Code and opencode; skip them for the Cursor CLI. [aws] if you use it
  2. edit the flavors in %s: the Dockerfile for the tools, isolagent.toml for the domains they reach
  3. isolagent build <flavor>   (a few minutes)
  4. cd into a project and: isolagent run
     (uses <flavor> if it is the only image built; otherwise --flavor <flavor>)
`, cfgPath, dir)
	return nil
}

// initProject writes a project's .isolagent.toml.
// dir must exist: writeNew creates missing directories, which here would turn
// a mistyped project path into a new, empty folder.
func initProject(dir string, out *os.File) error {
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s: no such directory", dir)
	case err != nil:
		return err
	case !fi.IsDir():
		return fmt.Errorf("%s: not a directory", dir)
	}
	return writeNew(filepath.Join(dir, config.ProjectFile), projectTemplate, out)
}

// writeNew writes content to path unless it exists, creating directories.
// O_EXCL makes "exists" include a symlink, dangling or not: a project file
// can be one the agent planted, and following it would write elsewhere.
func writeNew(path, content string, out *os.File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		fmt.Fprintf(out, "exists, left alone: %s\n", path)
		return nil
	} else if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s\n", path)
	return nil
}

// copyTree copies the files under src to dst, keeping each file's mode. Flavor
// directories hold regular files only.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p) // #nosec G122 -- copies the example flavors in this checkout into the user's own flavors_dir; no privilege boundary
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm()) // #nosec G703 -- target is under the user's own flavors_dir
	})
}
