package creds

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
)

// Credential is a token the egress gate adds on the way out, so the guest
// only ever holds a placeholder: the env var that carries it and the hosts it
// belongs to, exact names or .domain (the domain and its subdomains).
type Credential struct {
	Name, Env string
	Hosts     []string
}

// injectable are the credentials every sandbox gets injected when the host has them.
var injectable = []Credential{
	{"github", "GH_TOKEN", []string{".github.com"}},
	{"linear", "LINEAR_API_KEY", []string{"mcp.linear.app", "api.linear.app"}},
	// The Cursor CLI sends the key only to exchange it for a session token
	// (POST /auth/exchange_user_api_key); that token is real and stays in the guest.
	{"cursor", "CURSOR_API_KEY", []string{"api2.cursor.sh"}},
	// claude setup-token's long-lived subscription token, sent as Bearer.
	{"claude", "CLAUDE_CODE_OAUTH_TOKEN", []string{"api.anthropic.com"}},
}

// Custom is a credential declared in config.toml's [inject]: the value of env
// belongs to hosts. Its placeholder is named after the item (ItemName).
func Custom(env string, hosts []string) Credential {
	return Credential{ItemName(env), env, hosts}
}

// ItemName is the keychain item (on Linux, the Secret Service service) an
// [inject] env var is read from: lower case, with dashes for underscores, so
// MY_API_KEY is my-api-key, like the built-in items.
func ItemName(env string) string {
	return strings.ReplaceAll(strings.ToLower(env), "_", "-")
}

// Bedrock is the Bedrock API key (BedrockKey) as a credential. It belongs to
// region's two Bedrock hosts only: bedrock (the inference profiles Claude Code
// lists at start) and bedrock-runtime (the models). Other AWS traffic stays
// end to end.
func Bedrock(region string) Credential {
	return Credential{"bedrock", "AWS_BEARER_TOKEN_BEDROCK",
		[]string{"bedrock." + region + ".amazonaws.com", "bedrock-runtime." + region + ".amazonaws.com"}}
}

type secret struct {
	name, placeholder, value string
	hosts                    []string
}

// Injector puts real tokens back into requests in place of their placeholders.
type Injector struct{ secrets []secret }

// Placeholders swaps the values of injectable credentials in env (GH_TOKEN,
// LINEAR_API_KEY, CURSOR_API_KEY, CLAUDE_CODE_OAUTH_TOKEN, and extra, e.g. Bedrock(region) or Custom) for random placeholders,
// new for every sandbox start. It returns the env for the guest and an
// Injector holding the real values, which stay on the Mac. Other entries pass
// through unchanged.
func Placeholders(env []string, extra ...Credential) ([]string, *Injector) {
	inj := &Injector{}
	out := make([]string, 0, len(env))
	all := append(slices.Clone(injectable), extra...)
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		replaced := false
		for _, c := range all {
			if k == c.Env && v != "" {
				p := "isolagent-" + c.Name + "-" + randomHex(16)
				inj.secrets = append(inj.secrets, secret{name: c.Name, placeholder: p, value: v, hosts: c.Hosts})
				out = append(out, k+"="+p)
				replaced = true
			}
		}
		if !replaced {
			out = append(out, e)
		}
	}
	return out, inj
}

// Empty reports whether there's nothing to inject.
func (i *Injector) Empty() bool { return len(i.secrets) == 0 }

// Domains are the DNS domains the injector's hosts fall under, for the CA's
// name constraints.
func (i *Injector) Domains() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range i.secrets {
		for _, h := range s.hosts {
			d := strings.TrimPrefix(h, ".")
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// Applies reports whether requests to host may carry one of the credentials,
// and so must be decrypted to add it.
func (i *Injector) Applies(host string) bool {
	for _, s := range i.secrets {
		if hostMatches(s.hosts, host) {
			return true
		}
	}
	return false
}

// Inject replaces placeholders in req's Authorization header with the real
// values of the credentials that belong to req's host, and returns the names
// of those it used ("" if the request carried none). A placeholder sent to a
// host it doesn't belong to stays a placeholder.
func (i *Injector) Inject(req *http.Request) string {
	host := strings.ToLower(req.URL.Hostname())
	auth := req.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	var used []string
	for _, s := range i.secrets {
		if !hostMatches(s.hosts, host) {
			continue
		}
		if next := replaceSecret(auth, s); next != auth {
			auth = next
			used = append(used, s.name)
		}
	}
	if len(used) > 0 {
		req.Header.Set("Authorization", auth)
	}
	return strings.Join(used, ",")
}

// replaceSecret swaps s's placeholder for its value in an Authorization
// value: directly ("token X", "Bearer X"), or inside Basic's base64
// ("x-access-token:X", which is what git sends).
func replaceSecret(auth string, s secret) string {
	if scheme, b64, ok := strings.Cut(auth, " "); ok && strings.EqualFold(scheme, "Basic") {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || !strings.Contains(string(raw), s.placeholder) {
			return auth
		}
		return scheme + " " + base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(string(raw), s.placeholder, s.value)))
	}
	return strings.ReplaceAll(auth, s.placeholder, s.value)
}

func hostMatches(hosts []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, h := range hosts {
		if host == h || (strings.HasPrefix(h, ".") && (host == h[1:] || strings.HasSuffix(host, h))) {
			return true
		}
	}
	return false
}

func randomHex(n int) string {
	b := make([]byte, n/2)
	rand.Read(b)
	return hex.EncodeToString(b)
}
