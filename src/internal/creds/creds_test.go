package creds

import (
	"errors"
	"slices"
	"strings"
	"testing"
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
	"git config --global user.name":                          "Erkka",
	"git config --global user.email":                         "erkka@example.com",
	"gh auth token":                                          "gho_token",
	"security find-generic-password -s linear-api-key -w":    "lin_key",
	"security find-generic-password -s cursor-api-key -w":    "crsr_key",
	"security find-generic-password -s anthropic-api-key -w": "sk-ant-key",
}

func TestCollectEverything(t *testing.T) {
	r := collect(fakeRun(everything), noEnv, "darwin")
	want := []string{
		"GIT_AUTHOR_NAME=Erkka", "GIT_AUTHOR_EMAIL=erkka@example.com", "GIT_COMMITTER_NAME=Erkka", "GIT_COMMITTER_EMAIL=erkka@example.com",
		"GH_TOKEN=gho_token", "LINEAR_API_KEY=lin_key", "CURSOR_API_KEY=crsr_key", "ANTHROPIC_API_KEY=sk-ant-key", // gitleaks:allow (fake test values)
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
	}), noEnv, "darwin")
	if len(r.Env) != 4 || !strings.HasPrefix(r.Env[0], "GIT_AUTHOR_NAME=") {
		t.Errorf("env %q, want only the git author", r.Env)
	}
	if len(r.Notes) != 2 || !strings.Contains(r.Notes[0], "GitHub") || !strings.Contains(r.Notes[1], "Linear") {
		t.Errorf("notes %q, want GitHub and Linear (the Cursor and Anthropic keys are optional and silent)", r.Notes)
	}
}

func TestCollectEnvWins(t *testing.T) {
	env := map[string]string{"GH_TOKEN": "from-env", "GIT_USER_NAME": "Env Name", "GIT_USER_EMAIL": "env@example.com"}
	r := collect(fakeRun(everything), func(k string) string { return env[k] }, "darwin")
	if !slices.Contains(r.Env, "GH_TOKEN=from-env") || !slices.Contains(r.Env, "GIT_AUTHOR_NAME=Env Name") {
		t.Errorf("env %q, want the Mac's env to win", r.Env)
	}
}

func TestCollectHalfAGitAuthor(t *testing.T) {
	r := collect(fakeRun(map[string]string{"git config --global user.name": "Erkka"}), noEnv, "darwin")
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
	envKeys := map[string]string{"LINEAR_API_KEY": "lin_env", "CURSOR_API_KEY": "crsr_env", "ANTHROPIC_API_KEY": "sk-env"} // gitleaks:allow (fake test values)

	t.Run("keys from the environment", func(t *testing.T) {
		ran = nil
		r := collect(run, func(k string) string { return envKeys[k] }, "linux")
		for _, want := range []string{"LINEAR_API_KEY=lin_env", "ANTHROPIC_API_KEY=sk-env", "GH_TOKEN=gho_token"} {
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
		r := collect(secretTool("linear-api-key", "lin_secret"), noEnv, "linux")
		if !slices.Contains(r.Env, "LINEAR_API_KEY=lin_secret") {
			t.Errorf("env %q lacks the Secret Service key", r.Env)
		}
		if slices.Contains(ran, "security") {
			t.Errorf("ran security on Linux: %q", ran)
		}
	})
	t.Run("the environment wins over the Secret Service", func(t *testing.T) {
		r := collect(secretTool("linear-api-key", "lin_secret"), func(k string) string { return envKeys[k] }, "linux")
		if !slices.Contains(r.Env, "LINEAR_API_KEY=lin_env") || slices.Contains(r.Env, "LINEAR_API_KEY=lin_secret") {
			t.Errorf("env %q", r.Env)
		}
	})
	t.Run("no keys: the note says where to put one", func(t *testing.T) {
		r := collect(run, noEnv, "linux")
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
	r := collect(fakeRun(everything), func(k string) string { return env[k] }, "darwin")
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
			r := bedrockKey(tt.run, tt.getenv, tt.goos)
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
