// Package creds gathers the credentials and identity a sandbox gets from the
// Mac. Secrets stay on the Mac until a sandbox starts; then Collect returns
// them as env vars, and the tokens the egress gate can inject are swapped
// for placeholders (inject.go).
package creds

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Runner runs a host command and returns its trimmed stdout. Tests replace it.
type Runner func(name string, args ...string) (string, error)

// helperDir is the working directory of host helpers. isolagent's own is
// usually the project, which the agent can write, so a helper that reads
// config or modules from its cwd could pick up files the agent planted.
const helperDir = "/"

// Run is the real Runner. A failing command's stderr goes into the error,
// so e.g. an expired SSO login says so.
func Run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = helperDir
	out, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		err = fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(ee.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// secretTimeout bounds a [secrets] command: long enough to answer a Touch ID
// prompt, short enough that a hung manager doesn't hold the start for long.
var secretTimeout = 30 * time.Second // a var so tests can shorten it

// RunSecret is the Runner for [secrets] commands. Unlike Run it gives the
// command no stdin (a CLI that would prompt in the terminal fails instead of
// waiting) and drops stderr, which might hold the secret, so no note or log
// can carry it. It gives up after secretTimeout.
func RunSecret(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), secretTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = helperDir
	cmd.WaitDelay = time.Second // a child that keeps stdout open can't hold the start past the timeout
	out, err := cmd.Output()
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %s", secretTimeout)
	}
	return strings.TrimSpace(string(out)), err
}

// Sources are the [secrets] commands, by the env var each fills, and the
// Runner for them (RunSecret; tests replace it). A configured command is the
// only place its secret comes from: it wins over the env var, and when it
// fails there's no fallback to the keychain, whose copy may be stale.
//
// Workdir is the project folder on the host. The git author is what git
// would use there (the repo's own config, an includeIf, then global), so a
// per-repo identity carries into the sandbox. "" asks the global config only.
type Sources struct {
	Commands map[string][]string
	Run      Runner
	Workdir  string
}

// fromSource reads envKey from its [secrets] command. ok says whether one is
// configured; then v is the value, or "" with a note on why there's none.
func (s Sources) fromSource(envKey string) (v, note string, ok bool) {
	cmd, ok := s.Commands[envKey]
	if !ok {
		return "", "", false
	}
	v, err := s.Run(cmd[0], cmd[1:]...)
	switch {
	case err != nil:
		return "", fmt.Sprintf("%s: its [secrets] command (%s) failed: %v. Starting without it; run the command yourself to see why", envKey, shown(cmd), err), true
	case v == "":
		return "", fmt.Sprintf("%s: its [secrets] command (%s) printed nothing. Starting without it", envKey, shown(cmd)), true
	}
	return v, "", true
}

// shown is how a note names a [secrets] command: in full for a 1Password
// read (an op:// ref is a path, not a secret), else only the program, since
// other arguments can hold a token.
func shown(cmd []string) string {
	if len(cmd) == 3 && cmd[0] == "op" && cmd[1] == "read" && strings.HasPrefix(cmd[2], "op://") {
		return strings.Join(cmd, " ")
	}
	return cmd[0]
}

// Result is what the sandbox gets: env vars, and a note for each source that
// is missing (skipped, never fatal).
type Result struct {
	Env   []string
	Notes []string
}

// Collect gathers every source. A [secrets] command in src wins; then
// getenv, the host's environment, wins over the built-in commands.
func Collect(run Runner, getenv func(string) string, src Sources) Result {
	return collect(run, getenv, runtime.GOOS, src)
}

// keychain is the command that reads a secret from the OS's secret store: the
// macOS keychain, or on Linux the Secret Service (GNOME Keyring, KWallet,
// KeePassXC) through libsecret's secret-tool, where an item has the attribute
// service=<name>. Both answer with the bare secret and fail when it's not there.
func keychain(goos, service string) []string {
	if goos == "darwin" {
		return []string{"security", "find-generic-password", "-s", service, "-w"}
	}
	return []string{"secret-tool", "lookup", "service", service}
}

// store names where keychain looks, for the notes.
func store(goos, service string) string {
	if goos == "darwin" {
		return "keychain item " + service
	}
	return "Secret Service item service=" + service
}

// lookup reads envKey from the host's environment, else the output of cmd
// (none: env only). "" means not found.
func lookup(run Runner, getenv func(string) string, envKey string, cmd ...string) string {
	if v := strings.TrimSpace(getenv(envKey)); v != "" {
		return v
	}
	if len(cmd) == 0 {
		return ""
	}
	v, err := run(cmd[0], cmd[1:]...)
	if err != nil {
		return ""
	}
	return v
}

// gitConfig is the command that reads a git config key as git would in
// workdir: the repo's .git/config and includeIf rules before the global
// config. "" reads the global config only. The repo's config is writable by
// the agent, but git config --get runs no hooks or fsmonitor, so all it can
// change is the author, which the agent can set inside anyway.
func gitConfig(workdir, key string) []string {
	if workdir == "" {
		return []string{"git", "config", "--global", key}
	}
	return []string{"git", "-C", workdir, "config", "--get", key}
}

// token68 is what a token in an Authorization header may be (RFC 6750). The
// gate puts the injected credentials there, so one with quotes, spaces or a
// line break in it (a paste gone wrong) would fail every request, far from
// its cause.
var token68 = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// badToken is a note about an injected credential that can't be a token, or
// "" when it can. It never shows the value.
func badToken(envKey, v string) string {
	if token68.MatchString(v) {
		return ""
	}
	return fmt.Sprintf("%s has characters a token can't have (quotes, spaces or a line break?): not used", envKey)
}

func collect(run Runner, getenv func(string) string, goos string, src Sources) Result {
	var r Result
	// ghFailed is what a failed gh auth token said, so a gh too old to have
	// it (before 2.17, like Ubuntu 22.04's 2.4) isn't reported as logged out.
	// That gh prints the error on stdout when stdout isn't a terminal, so the
	// output counts too; it is only kept when the command failed, so it is
	// never a token.
	var ghFailed string
	run = func(run Runner) Runner {
		return func(name string, args ...string) (string, error) {
			v, err := run(name, args...)
			if name == "gh" && err != nil {
				ghFailed = v + "\n" + err.Error()
			}
			return v, err
		}
	}(run)
	// fromSource is set for a secret that has a [secrets] command, whose own
	// note replaces the "no …" note about the keychain or gh.
	fromSource := map[string]bool{}
	value := func(envKey string, cmd ...string) string {
		if v, note, ok := src.fromSource(envKey); ok {
			fromSource[envKey] = true
			if note != "" {
				r.Notes = append(r.Notes, note)
			}
			return v
		}
		return lookup(run, getenv, envKey, cmd...)
	}
	missing := func(envKey, note string) {
		if !fromSource[envKey] {
			r.Notes = append(r.Notes, note)
		}
	}

	name := value("GIT_USER_NAME", gitConfig(src.Workdir, "user.name")...)
	email := value("GIT_USER_EMAIL", gitConfig(src.Workdir, "user.email")...)
	if src.Workdir != "" {
		// git refusing the folder (safe.directory) mustn't lose the global
		// identity a start got before.
		if name == "" {
			name = lookup(run, getenv, "GIT_USER_NAME", gitConfig("", "user.name")...)
		}
		if email == "" {
			email = lookup(run, getenv, "GIT_USER_EMAIL", gitConfig("", "user.email")...)
		}
	}
	if name != "" && email != "" {
		r.Env = append(r.Env, "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+email)
	} else {
		r.Notes = append(r.Notes, "no git author (git config user.name and user.email): commits inside will fail")
	}

	if v := value("GH_TOKEN", "gh", "auth", "token"); v != "" {
		if note := badToken("GH_TOKEN", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "GH_TOKEN="+v)
		}
	} else if strings.Contains(ghFailed, `unknown command "token"`) {
		missing("GH_TOKEN", "no GitHub token: this gh is too old for 'gh auth token' (needs 2.17 or later): update gh, or set GH_TOKEN; until then gh and git push won't be authenticated")
	} else {
		missing("GH_TOKEN", "no GitHub token (gh missing or not logged in): gh and git push won't be authenticated")
	}

	if v := value("LINEAR_API_KEY", keychain(goos, "linear-api-key")...); v != "" {
		if note := badToken("LINEAR_API_KEY", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "LINEAR_API_KEY="+v)
		}
	} else {
		missing("LINEAR_API_KEY", "no Linear key ("+store(goos, "linear-api-key")+", or $LINEAR_API_KEY): the Linear MCP server won't be registered")
	}

	// Optional: without it, the Cursor CLI uses its own login (cursor-agent login, kept in the state dir).
	if v := value("CURSOR_API_KEY", keychain(goos, "cursor-api-key")...); v != "" {
		if note := badToken("CURSOR_API_KEY", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "CURSOR_API_KEY="+v)
		}
	}

	// Optional: without them, Claude Code uses its own login (/login, kept in the state dir) or Vertex.
	if v := value("CLAUDE_CODE_OAUTH_TOKEN", keychain(goos, "claude-code-oauth-token")...); v != "" {
		if note := badToken("CLAUDE_CODE_OAUTH_TOKEN", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "CLAUDE_CODE_OAUTH_TOKEN="+v)
		}
	}
	if v := value("ANTHROPIC_API_KEY", keychain(goos, "anthropic-api-key")...); v != "" {
		r.Env = append(r.Env, "ANTHROPIC_API_KEY="+v)
	}
	return r
}

// BedrockKey reads the Bedrock API key for [bedrock] without an account: its
// [secrets] command when there is one, else $AWS_BEARER_TOKEN_BEDROCK, else the keychain item bedrock-api-key (macOS) or
// Secret Service item service=bedrock-api-key (Linux). It's separate from Collect so the key is read only for a sandbox that
// uses it; Placeholders(env, Bedrock(region)) then keeps it on the host.
func BedrockKey(run Runner, getenv func(string) string, src Sources) Result {
	return bedrockKey(run, getenv, runtime.GOOS, src)
}

func bedrockKey(run Runner, getenv func(string) string, goos string, src Sources) Result {
	const envKey = "AWS_BEARER_TOKEN_BEDROCK"
	v, note, ok := src.fromSource(envKey)
	if note != "" {
		return Result{Notes: []string{note}}
	}
	if !ok {
		v = lookup(run, getenv, envKey, keychain(goos, "bedrock-api-key")...)
	}
	if v == "" {
		return Result{Notes: []string{"no Bedrock API key (" + store(goos, "bedrock-api-key") + ", or $" + envKey + "): the agent can't reach Bedrock"}}
	}
	if note := badToken(envKey, v); note != "" {
		return Result{Notes: []string{note}}
	}
	return Result{Env: []string{envKey + "=" + v}}
}

// Configured reads a credential declared in config.toml's [inject]: its
// [secrets] command when there is one, else $env, else the keychain item named
// after it (ItemName; on Linux the Secret Service item with that service).
// Placeholders(env, Custom(env, hosts)) then keeps it on the host.
func Configured(run Runner, getenv func(string) string, src Sources, env string) Result {
	return configured(run, getenv, runtime.GOOS, src, env)
}

func configured(run Runner, getenv func(string) string, goos string, src Sources, envKey string) Result {
	item := ItemName(envKey)
	v, note, ok := src.fromSource(envKey)
	if note != "" {
		return Result{Notes: []string{note}}
	}
	if !ok {
		v = lookup(run, getenv, envKey, keychain(goos, item)...)
	}
	if v == "" {
		return Result{Notes: []string{"no " + envKey + " (" + store(goos, item) + ", or $" + envKey + "): [inject] " + envKey + " is not set in the sandbox"}}
	}
	if note := badToken(envKey, v); note != "" {
		return Result{Notes: []string{note}}
	}
	return Result{Env: []string{envKey + "=" + v}}
}
