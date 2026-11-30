package creds

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func placeholderOf(t *testing.T, env []string, key string) string {
	t.Helper()
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, key+"="); ok {
			return v
		}
	}
	t.Fatalf("no %s in %q", key, env)
	return ""
}

func TestPlaceholders(t *testing.T) {
	env, inj := Placeholders([]string{"GIT_AUTHOR_NAME=Erkka", "GH_TOKEN=gho_real", "LINEAR_API_KEY=lin_real", "ANTHROPIC_API_KEY=sk-ant"})
	gh, lin := placeholderOf(t, env, "GH_TOKEN"), placeholderOf(t, env, "LINEAR_API_KEY")
	if !strings.HasPrefix(gh, "isolagent-github-") || !strings.HasPrefix(lin, "isolagent-linear-") || strings.Contains(strings.Join(env, " "), "_real") {
		t.Errorf("guest env %q still holds a real token or lacks placeholders", env)
	}
	if !slices.Contains(env, "GIT_AUTHOR_NAME=Erkka") || !slices.Contains(env, "ANTHROPIC_API_KEY=sk-ant") {
		t.Errorf("other entries changed: %q", env)
	}
	if got := inj.Domains(); !slices.Equal(got, []string{"github.com", "mcp.linear.app", "api.linear.app"}) {
		t.Errorf("domains %q", got)
	}
	if env2, _ := Placeholders([]string{"GH_TOKEN=gho_real"}); placeholderOf(t, env2, "GH_TOKEN") == gh {
		t.Error("the placeholder isn't new for each start")
	}
	if _, empty := Placeholders([]string{"GIT_AUTHOR_NAME=x"}); !empty.Empty() || len(empty.Domains()) != 0 {
		t.Error("nothing to inject, but the injector isn't empty")
	}
}

func TestInject(t *testing.T) {
	env, inj := Placeholders([]string{"GH_TOKEN=gho_real", "LINEAR_API_KEY=lin_real"})
	gh, lin := placeholderOf(t, env, "GH_TOKEN"), placeholderOf(t, env, "LINEAR_API_KEY")
	basic := func(user, pass string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	}
	tests := []struct {
		name, url, auth, want, used string
	}{
		{"gh's token header", "https://api.github.com/user", "token " + gh, "token gho_real", "github"},
		{"bearer", "https://api.github.com/graphql", "Bearer " + gh, "Bearer gho_real", "github"},
		{"git's basic auth", "https://github.com/me/repo.git/info/refs", basic("x-access-token", gh), basic("x-access-token", "gho_real"), "github"},
		{"linear mcp", "https://mcp.linear.app/mcp", "Bearer " + lin, "Bearer lin_real", "linear"},
		{"github token sent to linear stays a placeholder", "https://mcp.linear.app/mcp", "Bearer " + gh, "Bearer " + gh, ""},
		{"no placeholder: untouched", "https://api.github.com/user", "token gho_something_else", "token gho_something_else", ""},
		{"basic without a placeholder: untouched", "https://github.com/x", basic("u", "p"), basic("u", "p"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, _ := http.NewRequest("GET", tt.url, nil)
			req.Header.Set("Authorization", tt.auth)
			if used := inj.Inject(req); used != tt.used || req.Header.Get("Authorization") != tt.want {
				t.Errorf("used %q, header %q; want %q, %q", used, req.Header.Get("Authorization"), tt.used, tt.want)
			}
		})
	}
	req, _ := http.NewRequest("GET", "https://api.github.com/zen", nil) // no Authorization at all
	if used := inj.Inject(req); used != "" || req.Header.Get("Authorization") != "" {
		t.Errorf("a request without auth got %q", req.Header.Get("Authorization"))
	}
}

func TestCursorCredential(t *testing.T) {
	env, inj := Placeholders([]string{"CURSOR_API_KEY=crsr_real", "GH_TOKEN=gho_real"}) // gitleaks:allow (fake test values)
	key := placeholderOf(t, env, "CURSOR_API_KEY")
	if !strings.HasPrefix(key, "isolagent-cursor-") || strings.Contains(strings.Join(env, " "), "crsr_real") {
		t.Errorf("guest env %q still holds the key or lacks its placeholder", env)
	}
	for _, tt := range []struct{ url, want, used string }{
		{"https://api2.cursor.sh/auth/exchange_user_api_key", "Bearer crsr_real", "cursor"},
		{"https://agentn.global.api5.cursor.sh/x", "Bearer " + key, ""}, // only the exchange host gets the key
		{"https://api.github.com/user", "Bearer " + key, ""},
	} {
		req, _ := http.NewRequest("POST", tt.url, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if used := inj.Inject(req); used != tt.used || req.Header.Get("Authorization") != tt.want {
			t.Errorf("%s: Authorization %q used %q, want %q %q", tt.url, req.Header.Get("Authorization"), used, tt.want, tt.used)
		}
	}
}

func TestClaudeOAuthCredential(t *testing.T) {
	env, inj := Placeholders([]string{"CLAUDE_CODE_OAUTH_TOKEN=oat_real"}) // gitleaks:allow (fake test values)
	key := placeholderOf(t, env, "CLAUDE_CODE_OAUTH_TOKEN")
	if !strings.HasPrefix(key, "isolagent-claude-") || strings.Contains(strings.Join(env, " "), "oat_real") {
		t.Errorf("guest env %q still holds the token or lacks its placeholder", env)
	}
	for _, tt := range []struct{ url, want, used string }{
		{"https://api.anthropic.com/v1/messages", "Bearer oat_real", "claude"},
		{"https://claude.ai/x", "Bearer " + key, ""},
	} {
		req, _ := http.NewRequest("POST", tt.url, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if used := inj.Inject(req); used != tt.used || req.Header.Get("Authorization") != tt.want {
			t.Errorf("%s: Authorization %q used %q, want %q %q", tt.url, req.Header.Get("Authorization"), used, tt.want, tt.used)
		}
	}
}

func TestCustomCredential(t *testing.T) {
	custom := Custom("MY_API_KEY", []string{"api.example.com", ".internal.example"})
	env, inj := Placeholders([]string{"MY_API_KEY=my_real", "GH_TOKEN=gho_real"}, custom) // gitleaks:allow (fake test values)
	key := placeholderOf(t, env, "MY_API_KEY")
	if !strings.HasPrefix(key, "isolagent-my-api-key-") || strings.Contains(strings.Join(env, " "), "my_real") {
		t.Errorf("guest env %q still holds the key or lacks its placeholder", env)
	}
	if got := inj.Domains(); !slices.Equal(got, []string{"api.example.com", "internal.example", "github.com"}) {
		t.Errorf("CA domains %q", got)
	}
	for _, tt := range []struct{ url, want, used string }{
		{"https://api.example.com/v1/chat", "Bearer my_real", "my-api-key"},
		{"https://models.internal.example/v1", "Bearer my_real", "my-api-key"},
		{"https://www.example.com/", "Bearer " + key, ""}, // an exact host doesn't cover its siblings
		{"https://api.github.com/user", "Bearer " + key, ""},
	} {
		req, _ := http.NewRequest("POST", tt.url, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if used := inj.Inject(req); used != tt.used || req.Header.Get("Authorization") != tt.want {
			t.Errorf("%s: Authorization %q used %q, want %q %q", tt.url, req.Header.Get("Authorization"), used, tt.want, tt.used)
		}
	}
}

func TestApplies(t *testing.T) {
	_, inj := Placeholders([]string{"GH_TOKEN=gho_real"})
	for host, want := range map[string]bool{"github.com": true, "api.github.com": true, "uploads.github.com": true,
		"githubusercontent.com": false, "mcp.linear.app": false, "pypi.org": false, "notgithub.com": false} {
		if got := inj.Applies(host); got != want {
			t.Errorf("Applies(%s) = %v", host, got)
		}
	}
}

func TestBedrockCredential(t *testing.T) {
	env, inj := Placeholders([]string{"GH_TOKEN=gho_real", "AWS_BEARER_TOKEN_BEDROCK=ABSKreal"}, Bedrock("eu-north-1"))
	key := placeholderOf(t, env, "AWS_BEARER_TOKEN_BEDROCK")
	if !strings.HasPrefix(key, "isolagent-bedrock-") || strings.Contains(strings.Join(env, " "), "ABSKreal") {
		t.Errorf("guest env %q still holds the key or lacks its placeholder", env)
	}
	if got := inj.Domains(); !slices.Equal(got, []string{"github.com", "bedrock.eu-north-1.amazonaws.com", "bedrock-runtime.eu-north-1.amazonaws.com"}) {
		t.Errorf("domains %q", got)
	}
	for host, want := range map[string]bool{
		"bedrock.eu-north-1.amazonaws.com":         true,
		"bedrock-runtime.eu-north-1.amazonaws.com": true,
		"BEDROCK-RUNTIME.eu-north-1.amazonaws.com": true,
		"bedrock-runtime.us-east-1.amazonaws.com":  false, // another region
		"s3.eu-north-1.amazonaws.com":              false, // other AWS traffic stays end to end
		"x.bedrock.eu-north-1.amazonaws.com":       false, // exact names, not subdomains
	} {
		if inj.Applies(host) != want {
			t.Errorf("Applies(%s) = %v, want %v", host, !want, want)
		}
	}
	gh := placeholderOf(t, env, "GH_TOKEN")
	for _, tt := range []struct{ url, auth, want, used string }{
		{"https://bedrock.eu-north-1.amazonaws.com/inference-profiles?type=SYSTEM_DEFINED", "Bearer " + key, "Bearer ABSKreal", "bedrock"},
		{"https://bedrock-runtime.eu-north-1.amazonaws.com/model/m/invoke-with-response-stream", "Bearer " + key, "Bearer ABSKreal", "bedrock"},
		{"https://api.github.com/user", "Bearer " + key, "Bearer " + key, ""},                                   // the key, sent to GitHub: stays a placeholder
		{"https://bedrock-runtime.eu-north-1.amazonaws.com/model/m/invoke", "Bearer " + gh, "Bearer " + gh, ""}, // and GitHub's token to Bedrock
	} {
		req, _ := http.NewRequest("POST", tt.url, nil)
		req.Header.Set("Authorization", tt.auth)
		if used := inj.Inject(req); used != tt.used || req.Header.Get("Authorization") != tt.want {
			t.Errorf("%s: Authorization %q used %q, want %q %q", tt.url, req.Header.Get("Authorization"), used, tt.want, tt.used)
		}
	}
	// Without Bedrock(region) the key isn't a credential and would pass through
	// as is; that's why BedrockKey is read only for a sandbox in API-key mode.
	if env, _ := Placeholders([]string{"AWS_BEARER_TOKEN_BEDROCK=ABSKreal"}); !slices.Equal(env, []string{"AWS_BEARER_TOKEN_BEDROCK=ABSKreal"}) {
		t.Errorf("env %q", env)
	}
}
