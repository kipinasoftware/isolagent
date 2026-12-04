package creds

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeRun answers commands from a table; anything else fails, like a missing tool.
func fakeRun(answers map[string]string) Runner {
	return func(name string, args ...string) (string, error) {
		if v, ok := answers[name+" "+strings.Join(args, " ")]; ok {
			return v, nil
		}
		return "", errors.New("exec: not found")
	}
}

func noEnv(string) string { return "" }

var everything = map[string]string{
	"git config --global user.name":                                "Erkka",
	"git config --global user.email":                               "erkka@example.com",
	"gh auth token":                                                "gho_token", // gitleaks:allow (fake test values)
	"security find-generic-password -s linear-api-key -w":          "lin_key",
	"security find-generic-password -s cursor-api-key -w":          "crsr_key",
	"security find-generic-password -s claude-code-oauth-token -w": "sk-ant-oat-key",
	"security find-generic-password -s anthropic-api-key -w":       "sk-ant-key",
}

func TestCollectEverything(t *testing.T) {
	r := collect(fakeRun(everything), noEnv, "darwin", Sources{})
	want := []string{
		"GIT_AUTHOR_NAME=Erkka", "GIT_AUTHOR_EMAIL=erkka@example.com", "GIT_COMMITTER_NAME=Erkka", "GIT_COMMITTER_EMAIL=erkka@example.com",
		"GH_TOKEN=gho_token", "LINEAR_API_KEY=lin_key", "CURSOR_API_KEY=crsr_key", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat-key", "ANTHROPIC_API_KEY=sk-ant-key", // gitleaks:allow (fake test values)
	}
	if !slices.Equal(r.Env, want) || len(r.Notes) != 0 {
		t.Errorf("env %q notes %q", r.Env, r.Notes)
	}
}

// This Mac today: git author only. Everything else is skipped with a note.
func TestCollectMissingSources(t *testing.T) {
	r := collect(fakeRun(map[string]string{
		"git config --global user.name":  "Erkka",
		"git config --global user.email": "erkka@example.com",
		"gh auth token":                  "", // installed but logged out: empty output counts as missing
	}), noEnv, "darwin", Sources{})
	if len(r.Env) != 4 || !strings.HasPrefix(r.Env[0], "GIT_AUTHOR_NAME=") {
		t.Errorf("env %q, want only the git author", r.Env)
	}
	if len(r.Notes) != 2 || !strings.Contains(r.Notes[0], "GitHub") || !strings.Contains(r.Notes[1], "Linear") {
		t.Errorf("notes %q, want GitHub and Linear (the Cursor and Anthropic keys are optional and silent)", r.Notes)
	}
}

// Ubuntu 22.04's gh 2.4 is logged in but has no auth token command: say
// that, not "not logged in".
func TestCollectGhTooOld(t *testing.T) {
	run := func(name string, args ...string) (string, error) {
		if name == "gh" { // the error on stdout, as that gh does into a pipe
			return `unknown command "token" for "gh auth"`, errors.New("exit status 1")
		}
		return "", errors.New("exec: not found")
	}
	r := collect(run, noEnv, "linux", Sources{})
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "too old for 'gh auth token'") }) {
		t.Errorf("notes %q, want gh too old", r.Notes)
	}
}

func TestCollectEnvWins(t *testing.T) {
	env := map[string]string{"GH_TOKEN": "from-env", "GIT_USER_NAME": "Env Name", "GIT_USER_EMAIL": "env@example.com"}
	r := collect(fakeRun(everything), func(k string) string { return env[k] }, "darwin", Sources{})
	if !slices.Contains(r.Env, "GH_TOKEN=from-env") || !slices.Contains(r.Env, "GIT_AUTHOR_NAME=Env Name") {
		t.Errorf("env %q, want the Mac's env to win", r.Env)
	}
}

// A repo's own identity (its .git/config or an includeIf) beats the global one.
func TestCollectRepoGitAuthor(t *testing.T) {
	answers := map[string]string{
		"git -C /p config --get user.name":  "Repo Name",
		"git -C /p config --get user.email": "repo@example.com",
	}
	for k, v := range everything {
		answers[k] = v
	}
	r := collect(fakeRun(answers), noEnv, "darwin", Sources{Workdir: "/p"})
	if !slices.Contains(r.Env, "GIT_AUTHOR_EMAIL=repo@example.com") || !slices.Contains(r.Env, "GIT_COMMITTER_NAME=Repo Name") {
		t.Errorf("env %q, want the repo's author", r.Env)
	}
}

// git failing in the folder (safe.directory, say) falls back to the global identity.
func TestCollectRepoGitAuthorFallback(t *testing.T) {
	r := collect(fakeRun(everything), noEnv, "darwin", Sources{Workdir: "/p"})
	if !slices.Contains(r.Env, "GIT_AUTHOR_EMAIL=erkka@example.com") || !slices.Contains(r.Env, "GIT_AUTHOR_NAME=Erkka") {
		t.Errorf("env %q, want the global author", r.Env)
	}
}

// $GIT_USER_* still wins over a repo's config.
func TestCollectEnvWinsOverRepo(t *testing.T) {
	env := map[string]string{"GIT_USER_NAME": "Env Name", "GIT_USER_EMAIL": "env@example.com"}
	answers := map[string]string{"git -C /p config --get user.email": "repo@example.com"}
	for k, v := range everything {
		answers[k] = v
	}
	r := collect(fakeRun(answers), func(k string) string { return env[k] }, "darwin", Sources{Workdir: "/p"})
	if !slices.Contains(r.Env, "GIT_AUTHOR_EMAIL=env@example.com") {
		t.Errorf("env %q, want the env's author", r.Env)
	}
}

func TestCollectHalfAGitAuthor(t *testing.T) {
	r := collect(fakeRun(map[string]string{"git config --global user.name": "Erkka"}), noEnv, "darwin", Sources{})
	for _, e := range r.Env {
		if strings.HasPrefix(e, "GIT_") {
			t.Errorf("set %s without an email", e)
		}
	}
	if len(r.Notes) == 0 || !strings.Contains(r.Notes[0], "git author") {
		t.Errorf("notes %q", r.Notes)
	}
}

func TestKeychain(t *testing.T) {
	tests := []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"security", "find-generic-password", "-s", "linear-api-key", "-w"}},
		{"linux", []string{"secret-tool", "lookup", "service", "linear-api-key"}},
	}
	for _, tt := range tests {
		if got := keychain(tt.goos, "linear-api-key"); !slices.Equal(got, tt.want) {
			t.Errorf("keychain(%q) = %q, want %q", tt.goos, got, tt.want)
		}
	}
}

// On Linux the same items come from the Secret Service, and no macOS command is run.
func TestCollectOnLinux(t *testing.T) {
	var ran []string
	run := func(name string, args ...string) (string, error) {
		ran = append(ran, name)
		return fakeRun(everything)(name, args...)
	}
	secretTool := func(item, secret string) Runner {
		return func(name string, args ...string) (string, error) {
			ran = append(ran, name)
			if name == "secret-tool" && strings.Join(args, " ") == "lookup service "+item {
				return secret, nil
			}
			return fakeRun(everything)(name, args...)
		}
	}
	envKeys := map[string]string{"LINEAR_API_KEY": "lin_env", "CURSOR_API_KEY": "crsr_env", "CLAUDE_CODE_OAUTH_TOKEN": "oat_env", "ANTHROPIC_API_KEY": "sk-env"} // gitleaks:allow (fake test values)

	t.Run("keys from the environment", func(t *testing.T) {
		ran = nil
		r := collect(run, func(k string) string { return envKeys[k] }, "linux", Sources{})
		for _, want := range []string{"LINEAR_API_KEY=lin_env", "CLAUDE_CODE_OAUTH_TOKEN=oat_env", "ANTHROPIC_API_KEY=sk-env", "GH_TOKEN=gho_token"} { // gitleaks:allow (fake test values)
			if !slices.Contains(r.Env, want) {
				t.Errorf("env %q lacks %q", r.Env, want)
			}
		}
		if slices.Contains(ran, "security") || slices.Contains(ran, "secret-tool") {
			t.Errorf("asked a secret store although the environment had the keys: %q", ran)
		}
		if len(r.Notes) != 0 {
			t.Errorf("notes %q", r.Notes)
		}
	})
	t.Run("keys from the Secret Service", func(t *testing.T) {
		ran = nil
		r := collect(secretTool("linear-api-key", "lin_secret"), noEnv, "linux", Sources{})
		if !slices.Contains(r.Env, "LINEAR_API_KEY=lin_secret") {
			t.Errorf("env %q lacks the Secret Service key", r.Env)
		}
		if slices.Contains(ran, "security") {
			t.Errorf("ran security on Linux: %q", ran)
		}
	})
	t.Run("the environment wins over the Secret Service", func(t *testing.T) {
		r := collect(secretTool("linear-api-key", "lin_secret"), func(k string) string { return envKeys[k] }, "linux", Sources{})
		if !slices.Contains(r.Env, "LINEAR_API_KEY=lin_env") || slices.Contains(r.Env, "LINEAR_API_KEY=lin_secret") {
			t.Errorf("env %q", r.Env)
		}
	})
	t.Run("no keys: the note says where to put one", func(t *testing.T) {
		r := collect(run, noEnv, "linux", Sources{})
		for _, e := range r.Env {
			if strings.HasPrefix(e, "LINEAR_API_KEY=") || strings.HasPrefix(e, "ANTHROPIC_API_KEY=") {
				t.Errorf("got %s without it being set", e)
			}
		}
		if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "Secret Service item service=linear-api-key, or $LINEAR_API_KEY") {
			t.Errorf("notes %q", r.Notes)
		}
	})
}

func TestBadToken(t *testing.T) {
	tests := []struct {
		name, value string
		ok          bool
	}{
		{"bedrock key (base64)", "ABSKQmVkcm9ja0FQSUtleS1hYmMxMjM0NQ==", true},
		{"github token", "gho_16C7e42F292c6912E7710c838347Ae178B4a", true},
		{"linear key", "lin_api_abc123", true},
		{"url-safe characters", "a-b.c_d~e+f/g", true},
		{"quoted", `"ABSKabc"`, false},
		{"single-quoted", `'ABSKabc'`, false},
		{"space inside", "ABSK abc", false},
		{"line break inside", "ABSK\nabc", false},
		{"= not at the end", "ab=cd", false},
		{"non-ASCII", "ABSK’abc", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			note := badToken("AWS_BEARER_TOKEN_BEDROCK", tt.value)
			if (note == "") != tt.ok {
				t.Errorf("badToken(%q) = %q, want ok=%v", tt.value, note, tt.ok)
			}
			if note != "" && (strings.Contains(note, tt.value) || !strings.Contains(note, "AWS_BEARER_TOKEN_BEDROCK")) {
				t.Errorf("note %q must name the variable and never show the value", note)
			}
		})
	}
}

// A GitHub token or Linear key that can't be a token is dropped with a note, not injected.
func TestCollectRejectsBadTokens(t *testing.T) {
	env := map[string]string{"GH_TOKEN": `"gho_quoted"`, "LINEAR_API_KEY": "lin key", "CURSOR_API_KEY": "crsr\nkey"} // gitleaks:allow (fake test values)
	r := collect(fakeRun(everything), func(k string) string { return env[k] }, "darwin", Sources{})
	for _, e := range r.Env {
		if strings.HasPrefix(e, "GH_TOKEN=") || strings.HasPrefix(e, "LINEAR_API_KEY=") || strings.HasPrefix(e, "CURSOR_API_KEY=") {
			t.Errorf("got %s; a bad token must not be used", e)
		}
	}
	notes := strings.Join(r.Notes, "\n")
	if !strings.Contains(notes, "GH_TOKEN has characters") || !strings.Contains(notes, "LINEAR_API_KEY has characters") || !strings.Contains(notes, "CURSOR_API_KEY has characters") {
		t.Errorf("notes %q, want one for each bad token", r.Notes)
	}
}

func TestBedrockKey(t *testing.T) {
	const keychainCmd = "security find-generic-password -s bedrock-api-key -w"
	const secretCmd = "secret-tool lookup service bedrock-api-key"
	var ran []string
	run := func(answers map[string]string) Runner {
		return func(name string, args ...string) (string, error) {
			ran = append(ran, name)
			return fakeRun(answers)(name, args...)
		}
	}
	envWith := func(v string) func(string) string {
		return func(k string) string {
			if k == "AWS_BEARER_TOKEN_BEDROCK" {
				return v
			}
			return ""
		}
	}
	tests := []struct {
		name     string
		run      Runner
		getenv   func(string) string
		goos     string
		env      string // the one env entry, or "" for none
		note     string // a substring of the one note, or "" for none
		keychain bool   // whether the OS's secret store may be asked
	}{
		{"from the environment", run(nil), envWith("ABSKfromenv"), "darwin", "AWS_BEARER_TOKEN_BEDROCK=ABSKfromenv", "", false},
		{"from the keychain", run(map[string]string{keychainCmd: "ABSKfromkeychain"}), noEnv, "darwin", "AWS_BEARER_TOKEN_BEDROCK=ABSKfromkeychain", "", true},
		{"environment wins", run(map[string]string{keychainCmd: "ABSKfromkeychain"}), envWith("ABSKfromenv"), "darwin", "AWS_BEARER_TOKEN_BEDROCK=ABSKfromenv", "", false},
		{"none on the Mac", run(nil), noEnv, "darwin", "", "keychain item bedrock-api-key", true},
		{"from the Secret Service", run(map[string]string{secretCmd: "ABSKfromsecret"}), noEnv, "linux", "AWS_BEARER_TOKEN_BEDROCK=ABSKfromsecret", "", true},
		{"none on Linux", run(map[string]string{keychainCmd: "ABSKfromkeychain"}), noEnv, "linux", "", "Secret Service item service=bedrock-api-key, or $AWS_BEARER_TOKEN_BEDROCK", true},
		{"quoted", run(nil), envWith(`"ABSKquoted"`), "darwin", "", "AWS_BEARER_TOKEN_BEDROCK has characters", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ran = nil
			r := bedrockKey(tt.run, tt.getenv, tt.goos, Sources{})
			if (tt.env == "" && len(r.Env) != 0) || (tt.env != "" && !slices.Equal(r.Env, []string{tt.env})) {
				t.Errorf("env %q, want %q", r.Env, tt.env)
			}
			if (tt.note == "" && len(r.Notes) != 0) || (tt.note != "" && (len(r.Notes) != 1 || !strings.Contains(r.Notes[0], tt.note))) {
				t.Errorf("notes %q, want one containing %q", r.Notes, tt.note)
			}
			if !tt.keychain && (slices.Contains(ran, "security") || slices.Contains(ran, "secret-tool")) {
				t.Errorf("asked the keychain: %q", ran)
			}
			if strings.Contains(strings.Join(r.Notes, " "), "ABSK") {
				t.Errorf("a note shows the key: %q", r.Notes)
			}
		})
	}
}

func TestSecretSources(t *testing.T) {
	// The manager's CLI answers for GH_TOKEN; for LINEAR_API_KEY it fails.
	manager := fakeRun(map[string]string{"op read op://Work/GitHub/token": "gho_from_op"}) // gitleaks:allow (fake test values)
	src := Sources{Commands: map[string][]string{
		"GH_TOKEN":       {"op", "read", "op://Work/GitHub/token"},
		"LINEAR_API_KEY": {"vault", "kv", "get", "-field=key", "secret/linear-s3cr3t-path"},
	}, Run: manager}
	env := map[string]string{"GH_TOKEN": "from-env", "LINEAR_API_KEY": "lin_env"} // gitleaks:allow (fake test values)
	r := collect(fakeRun(everything), func(k string) string { return env[k] }, "darwin", src)

	if !slices.Contains(r.Env, "GH_TOKEN=gho_from_op") { // gitleaks:allow (fake test values)
		t.Errorf("env %q: the configured source must win over the env var and gh", r.Env)
	}
	for _, e := range r.Env {
		if strings.HasPrefix(e, "LINEAR_API_KEY=") {
			t.Errorf("got %s: a failed source must not fall back to the env var or keychain", e)
		}
	}
	if !slices.Contains(r.Env, "CURSOR_API_KEY=crsr_key") { // no source: the keychain as before // gitleaks:allow (fake test values)
		t.Errorf("env %q: secrets without a source must still come from the keychain", r.Env)
	}
	notes := strings.Join(r.Notes, "\n")
	if len(r.Notes) != 1 || !strings.Contains(notes, "LINEAR_API_KEY: its [secrets] command (vault) failed") {
		t.Errorf("notes %q, want only the failed source's (no 'no Linear key' note too)", r.Notes)
	}
	if strings.Contains(notes, "s3cr3t") {
		t.Errorf("note %q shows the command's arguments, which can hold a token", notes)
	}

	t.Run("empty output", func(t *testing.T) {
		src := Sources{Commands: map[string][]string{"GH_TOKEN": {"op", "read", "x"}}, Run: fakeRun(map[string]string{"op read x": ""})}
		r := collect(fakeRun(everything), noEnv, "darwin", src)
		if slices.ContainsFunc(r.Env, func(e string) bool { return strings.HasPrefix(e, "GH_TOKEN=") }) ||
			!strings.Contains(strings.Join(r.Notes, "\n"), "GH_TOKEN: its [secrets] command (op) printed nothing") {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("a bad value is checked like any token", func(t *testing.T) {
		src := Sources{Commands: map[string][]string{"GH_TOKEN": {"op", "read", "x"}}, Run: fakeRun(map[string]string{"op read x": "gho one"})}
		r := collect(fakeRun(everything), noEnv, "darwin", src)
		if !strings.Contains(strings.Join(r.Notes, "\n"), "GH_TOKEN has characters") {
			t.Errorf("notes %q", r.Notes)
		}
	})
	t.Run("the Bedrock key", func(t *testing.T) {
		src := Sources{Commands: map[string][]string{"AWS_BEARER_TOKEN_BEDROCK": {"op", "read", "x"}}, Run: fakeRun(map[string]string{"op read x": "ABSKfromop"})}
		keychainToo := fakeRun(map[string]string{"security find-generic-password -s bedrock-api-key -w": "ABSKkeychain"})
		if r := bedrockKey(keychainToo, noEnv, "darwin", src); !slices.Equal(r.Env, []string{"AWS_BEARER_TOKEN_BEDROCK=ABSKfromop"}) {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
		src.Commands["AWS_BEARER_TOKEN_BEDROCK"] = []string{"op", "read", "op://Private/Bedrock/credential"}
		src.Run = fakeRun(nil) // fails
		// The note shows an op:// ref in full: it's a path, and it's what to run to see why.
		if r := bedrockKey(keychainToo, noEnv, "darwin", src); len(r.Env) != 0 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "(op read op://Private/Bedrock/credential) failed") {
			t.Errorf("env %q notes %q, want no key and only the source's note", r.Env, r.Notes)
		}
	})
}

// RunSecret runs real commands: sh is on every host the tests run on.
func TestRunSecret(t *testing.T) {
	if v, err := RunSecret("sh", "-c", "echo '  tok_123  '"); err != nil || v != "tok_123" {
		t.Errorf("got %q %v", v, err)
	}
	// stderr is dropped, so the error can't carry what a failing CLI printed.
	if _, err := RunSecret("sh", "-c", "echo tok_leaked >&2; exit 3"); err == nil || strings.Contains(err.Error(), "tok_leaked") {
		t.Errorf("err %v: want a failure without the command's stderr", err)
	}
	// No stdin: a CLI that would wait for input sees end of file at once.
	if v, err := RunSecret("sh", "-c", "read x || echo no-input"); err != nil || v != "no-input" {
		t.Errorf("got %q %v", v, err)
	}
	defer func(d time.Duration) { secretTimeout = d }(secretTimeout)
	secretTimeout = 200 * time.Millisecond
	start := time.Now()
	if _, err := RunSecret("sleep", "5"); err == nil || !strings.Contains(err.Error(), "timed out after 200ms") || time.Since(start) > 3*time.Second {
		t.Errorf("err %v after %s: want a timeout", err, time.Since(start))
	}
}

func TestConfigured(t *testing.T) {
	item := map[string]string{"security find-generic-password -s my-api-key -w": "from_keychain"}
	t.Run("from the environment", func(t *testing.T) {
		r := configured(fakeRun(item), func(k string) string { return map[string]string{"MY_API_KEY": "from_env"}[k] }, "darwin", Sources{}, "MY_API_KEY")
		if !slices.Equal(r.Env, []string{"MY_API_KEY=from_env"}) || len(r.Notes) != 0 {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("from the keychain, named after the variable", func(t *testing.T) {
		r := configured(fakeRun(item), noEnv, "darwin", Sources{}, "MY_API_KEY")
		if !slices.Equal(r.Env, []string{"MY_API_KEY=from_keychain"}) || len(r.Notes) != 0 {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("from the Secret Service on Linux", func(t *testing.T) {
		run := func(name string, args ...string) (string, error) {
			if name == "secret-tool" && strings.Join(args, " ") == "lookup service my-api-key" {
				return "from_secret_service", nil
			}
			return "", errors.New("not found")
		}
		if r := configured(run, noEnv, "linux", Sources{}, "MY_API_KEY"); !slices.Equal(r.Env, []string{"MY_API_KEY=from_secret_service"}) {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("from a [secrets] command first", func(t *testing.T) {
		src := Sources{Commands: map[string][]string{"MY_API_KEY": {"vault", "read"}}, Run: func(name string, args ...string) (string, error) { return "from_vault", nil }}
		if r := configured(fakeRun(item), noEnv, "darwin", src, "MY_API_KEY"); !slices.Equal(r.Env, []string{"MY_API_KEY=from_vault"}) {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("missing: a note naming the places looked", func(t *testing.T) {
		r := configured(fakeRun(nil), noEnv, "darwin", Sources{}, "MY_API_KEY")
		if len(r.Env) != 0 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "my-api-key") || !strings.Contains(r.Notes[0], "$MY_API_KEY") {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
	t.Run("a value that can't be a token", func(t *testing.T) {
		r := configured(fakeRun(nil), func(string) string { return "two words" }, "darwin", Sources{}, "MY_API_KEY")
		if len(r.Env) != 0 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "MY_API_KEY has characters") {
			t.Errorf("env %q notes %q", r.Env, r.Notes)
		}
	})
}

// Host helpers run in /, not in isolagent's cwd, which is usually the
// project the agent can write.
func TestHelpersRunInRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, run := range map[string]Runner{"Run": Run, "RunSecret": RunSecret} { // gitleaks:allow (function names, not secrets)
		if out, err := run("pwd"); err != nil || out != "/" {
			t.Errorf("%s: cwd %q, %v; want /", name, out, err)
		}
	}
}
