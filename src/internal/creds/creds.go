// Package creds gathers the credentials and identity a sandbox gets from the
// Mac. Secrets stay on the Mac until a sandbox starts; then Collect returns
// them as env vars, and the tokens the egress gate can inject are swapped
// for placeholders (inject.go).
package creds

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// Runner runs a host command and returns its trimmed stdout. Tests replace it.
type Runner func(name string, args ...string) (string, error)

// Run is the real Runner. A failing command's stderr goes into the error,
// so e.g. an expired SSO login says so.
func Run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		err = fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(ee.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// Result is what the sandbox gets: env vars, and a note for each source that
// is missing (skipped, never fatal).
type Result struct {
	Env   []string
	Notes []string
}

// Collect gathers every source. getenv reads the host's environment, which
// wins over the commands.
func Collect(run Runner, getenv func(string) string) Result {
	return collect(run, getenv, runtime.GOOS)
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

func collect(run Runner, getenv func(string) string, goos string) Result {
	var r Result
	value := func(envKey string, cmd ...string) string { return lookup(run, getenv, envKey, cmd...) }

	name := value("GIT_USER_NAME", "git", "config", "--global", "user.name")
	email := value("GIT_USER_EMAIL", "git", "config", "--global", "user.email")
	if name != "" && email != "" {
		r.Env = append(r.Env, "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+email)
	} else {
		r.Notes = append(r.Notes, "no git author (git config --global user.name and user.email): commits inside will fail")
	}

	if v := value("GH_TOKEN", "gh", "auth", "token"); v != "" {
		if note := badToken("GH_TOKEN", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "GH_TOKEN="+v)
		}
	} else {
		r.Notes = append(r.Notes, "no GitHub token (gh missing or not logged in): gh and git push won't be authenticated")
	}

	if v := value("LINEAR_API_KEY", keychain(goos, "linear-api-key")...); v != "" {
		if note := badToken("LINEAR_API_KEY", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "LINEAR_API_KEY="+v)
		}
	} else {
		r.Notes = append(r.Notes, "no Linear key ("+store(goos, "linear-api-key")+", or $LINEAR_API_KEY): the Linear MCP server won't be registered")
	}

	// Optional: without it, the Cursor CLI uses its own login (cursor-agent login, kept in the state dir).
	if v := value("CURSOR_API_KEY", keychain(goos, "cursor-api-key")...); v != "" {
		if note := badToken("CURSOR_API_KEY", v); note != "" {
			r.Notes = append(r.Notes, note)
		} else {
			r.Env = append(r.Env, "CURSOR_API_KEY="+v)
		}
	}

	// Optional: without it, Claude Code uses its own login (/login, kept in the state dir) or Vertex.
	if v := value("ANTHROPIC_API_KEY", keychain(goos, "anthropic-api-key")...); v != "" {
		r.Env = append(r.Env, "ANTHROPIC_API_KEY="+v)
	}
	return r
}

// BedrockKey reads the Bedrock API key for [bedrock] without an account:
// $AWS_BEARER_TOKEN_BEDROCK, else the keychain item bedrock-api-key (macOS) or
// Secret Service item service=bedrock-api-key (Linux). It's separate from Collect so the key is read only for a sandbox that
// uses it; Placeholders(env, Bedrock(region)) then keeps it on the host.
func BedrockKey(run Runner, getenv func(string) string) Result {
	return bedrockKey(run, getenv, runtime.GOOS)
}

func bedrockKey(run Runner, getenv func(string) string, goos string) Result {
	const envKey = "AWS_BEARER_TOKEN_BEDROCK"
	v := lookup(run, getenv, envKey, keychain(goos, "bedrock-api-key")...)
	if v == "" {
		return Result{Notes: []string{"no Bedrock API key (" + store(goos, "bedrock-api-key") + ", or $" + envKey + "): the agent can't reach Bedrock"}}
	}
	if note := badToken(envKey, v); note != "" {
		return Result{Notes: []string{note}}
	}
	return Result{Env: []string{envKey + "=" + v}}
}
