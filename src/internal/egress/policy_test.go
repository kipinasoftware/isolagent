package egress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// Rules as they'd come from a settings file's allow list: spaces, case and
// a trailing dot are tolerated.
var testRules = []string{"claude.ai", "  .github.com", ".US-East-1.amazonaws.com", "sts.amazonaws.com."}

func TestCheck(t *testing.T) {
	p, err := NewPolicy(testRules, "rules")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		host    string
		port    int
		connect bool
		allow   bool
		detail  string // the rule when allowed, part of the reason when denied
	}{
		{"claude.ai", 443, true, true, "claude.ai"},
		{"www.claude.ai", 443, true, false, "no rule matches www.claude.ai"}, // exact rules don't cover subdomains
		{"github.com", 443, true, true, ".github.com"},                       // .domain covers the domain itself
		{"api.github.com", 443, true, true, ".github.com"},
		{"codeload.api.github.com", 443, true, true, ".github.com"},
		{"notgithub.com", 443, true, false, "no rule matches"}, // a suffix must start at a dot
		{"github.com.evil.com", 443, true, false, "no rule matches"},
		{"API.GitHub.COM", 443, true, true, ".github.com"},  // case doesn't matter
		{"api.github.com.", 443, true, true, ".github.com"}, // nor a trailing dot
		{"s3.us-east-1.amazonaws.com", 443, true, true, ".us-east-1.amazonaws.com"},
		{"s3.eu-west-1.amazonaws.com", 443, true, false, "no rule matches"},
		{"sts.amazonaws.com", 443, true, true, "sts.amazonaws.com"},
		{"github.com", 80, false, true, ".github.com"},
		{"github.com", 22, true, false, "only go to port 443, not 22"},
		{"github.com", 443, false, false, "plain HTTP only goes to port 80, not 443"},
		{"140.82.121.4", 443, true, false, "IP addresses"},
		{"[2606:50c0:8000::153]", 443, true, false, "IP addresses"},
		{"example.com", 443, true, false, "no rule matches example.com"},
	}
	for _, tt := range tests {
		d := p.Check(tt.host, tt.port, tt.connect)
		got := d.Rule
		if !d.Allow {
			got = d.Reason
		}
		if d.Allow != tt.allow || !strings.Contains(got, tt.detail) {
			t.Errorf("Check(%s, %d, connect=%v) = %+v; want allow=%v with %q", tt.host, tt.port, tt.connect, d, tt.allow, tt.detail)
		}
	}
}

func TestNewPolicyRejects(t *testing.T) {
	for _, rule := range []string{"*.github.com", "https://github.com", "github.com:443", "github.com/path", "two words", "..github.com", ".", "exa_mple.com", ""} {
		_, err := NewPolicy([]string{"claude.ai", rule}, "rules")
		if err == nil || !strings.Contains(err.Error(), "rules: allow[1]:") {
			t.Errorf("%q: got %v, want an error naming entry 1", rule, err)
		}
	}
}

func TestEmptyPolicyDeniesAll(t *testing.T) {
	p, err := NewPolicy(nil, "rules")
	if err != nil {
		t.Fatal(err)
	}
	if d := p.Check("github.com", 443, true); d.Allow {
		t.Errorf("an empty policy allowed %+v", d)
	}
}

// loadFile reads a settings file's allow list into a policy, as the gate does.
func loadFile(path string) (*Policy, error) {
	rules, err := config.AllowRules(path)
	if err != nil {
		return nil, err
	}
	return NewPolicy(rules, path)
}

// The example flavor's settings must load, and allow what its Dockerfile needs.
func TestLoadExampleAllowlist(t *testing.T) {
	p, err := loadFile("../../../examples/claude-sandbox/" + config.FlavorFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"api.anthropic.com", "claude.ai", "github.com"} {
		if d := p.Check(host, 443, true); !d.Allow {
			t.Errorf("denies %s: %+v", host, d)
		}
	}
}

// The allowlists in your flavors_dir must load, when you have a config.
func TestLoadRealAllowlists(t *testing.T) {
	if _, err := loadFile("/no/such/rules"); err == nil {
		t.Error("loading a missing file succeeded")
	}
	home, _ := os.UserHomeDir()
	c, err := config.Load(config.Path(home), home)
	if err != nil {
		t.Skipf("no usable config: %v", err)
	}
	for _, flavor := range []string{"claude-sandbox", "opencode-sandbox"} {
		path := filepath.Join(c.FlavorsDir, flavor, config.FlavorFile)
		if _, err := os.Stat(path); err != nil {
			t.Logf("skipping %s", path)
			continue
		}
		if _, err := loadFile(path); err != nil {
			t.Error(err)
		}
	}
}

// A zoned IPv6 literal isn't an IP to net.ParseIP, but the dialer takes it
// as one; with a free-form zone it would match a .domain rule. Only plain
// host names reach the rules.
func TestCheckRefusesNonNames(t *testing.T) {
	p, _ := NewPolicy([]string{".github.com"}, "rules")
	for _, host := range []string{
		"::ffff:127.0.0.1%.github.com",
		"[::ffff:127.0.0.1%.github.com]",
		"::1%.github.com",
		"fe80::1%en0.github.com",
		"evil.example/.github.com",
		"",
	} {
		if d := p.Check(host, 443, true); d.Allow {
			t.Errorf("%q allowed by %s", host, d.Rule)
		}
	}
	if d := p.Check("api.github.com", 443, true); !d.Allow {
		t.Errorf("a plain name stopped: %s", d.Reason)
	}
}
