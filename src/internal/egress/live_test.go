package egress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/config"
)

func TestDenyRules(t *testing.T) {
	// The deny line comes first for one domain and last for the other: order doesn't matter.
	p, err := NewPolicy([]string{"!gist.github.com", ".github.com", ".example.com", "!.internal.example.com"}, "rules")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		host  string
		allow bool
		want  string
	}{
		{"api.github.com", true, ".github.com"},
		{"gist.github.com", false, "denied by rule !gist.github.com"},
		{"x.gist.github.com", true, ".github.com"}, // an exact deny doesn't cover subdomains
		{"www.example.com", true, ".example.com"},
		{"db.internal.example.com", false, "denied by rule !.internal.example.com"},
		{"internal.example.com", false, "denied by rule !.internal.example.com"},
	}
	for _, tt := range tests {
		d := p.Check(tt.host, 443, true)
		got := d.Rule
		if !d.Allow {
			got = d.Reason
		}
		if d.Allow != tt.allow || got != tt.want {
			t.Errorf("%s: %+v, want allow=%v %q", tt.host, d, tt.allow, tt.want)
		}
	}
	if _, err := NewPolicy([]string{"!*.github.com"}, "rules"); err == nil {
		t.Error("a bad deny rule was accepted")
	}
}

// writeRules writes a settings file with the given allow rules and moves its
// time forward, so a change is seen even within the file system's time
// resolution. A rule given as a bare word without quotes breaks the TOML.
func writeRules(t *testing.T, path string, step int, rules ...string) {
	t.Helper()
	body := "allow = [" + strings.Join(rules, ", ") + "]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(time.Duration(step) * time.Second)
	os.Chtimes(path, ts, ts)
}

func TestLivePolicyReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), config.FlavorFile)
	writeRules(t, path, 1, `"claude.ai"`)
	var notes []string
	lp, err := NewLivePolicy(path, nil, config.AllowRules, func(s string) { notes = append(notes, s) })
	if err != nil {
		t.Fatal(err)
	}
	allowed := func(host string) bool { return lp.Check(host, 443, true).Allow }
	if !allowed("claude.ai") || allowed("example.com") {
		t.Fatal("initial rules wrong")
	}

	writeRules(t, path, 2, `"claude.ai"`, `"example.com"`) // edited while running
	if !allowed("example.com") {
		t.Error("a rule added to the file didn't take effect")
	}
	writeRules(t, path, 3, `"claude.ai"`, `"example.com"`, `"https://oops"`) // a typo
	if !allowed("example.com") || !allowed("claude.ai") {
		t.Error("a broken edit dropped the previous rules")
	}
	if len(notes) < 2 || !strings.Contains(notes[len(notes)-1], "kept the previous rules") {
		t.Errorf("notes %q", notes)
	}
	n := len(notes)
	allowed("example.com")
	if len(notes) != n {
		t.Error("the broken-file message repeats on every request")
	}
	os.Remove(path) // deleted: deny all
	if allowed("claude.ai") {
		t.Error("still allowing after the rules file was deleted")
	}
	writeRules(t, path, 4, `"claude.ai"`) // back
	if !allowed("claude.ai") {
		t.Error("rules not picked up when the file came back")
	}
}

func TestLivePolicyStart(t *testing.T) {
	dir := t.TempDir()
	lp, err := NewLivePolicy(filepath.Join(dir, "missing.toml"), nil, config.AllowRules, nil)
	if err != nil || lp.Check("claude.ai", 443, true).Allow {
		t.Errorf("missing file at start: %v, want deny all", err)
	}
	broken := filepath.Join(dir, "broken.toml")
	writeRules(t, broken, 1, `"*.github.com"`)
	if _, err := NewLivePolicy(broken, nil, config.AllowRules, nil); err == nil {
		t.Error("a bad rule at start was accepted")
	}
	writeRules(t, broken, 2, `claude.ai`) // not TOML
	if _, err := NewLivePolicy(broken, nil, config.AllowRules, nil); err == nil {
		t.Error("a broken file at start was accepted")
	}
}

func TestLivePolicyAllow(t *testing.T) {
	path := filepath.Join(t.TempDir(), config.FlavorFile)
	writeRules(t, path, 1, `"claude.ai"`, `"!evil.example.com"`)
	lp, _ := NewLivePolicy(path, nil, config.AllowRules, nil)
	if lp.Check("example.com", 443, true).Allow {
		t.Fatal("allowed before isolagent allow")
	}
	if r, err := lp.Allow(".Example.com"); err != nil || r != ".example.com" {
		t.Fatalf("Allow: %q %v", r, err)
	}
	if d := lp.Check("www.example.com", 443, true); !d.Allow || d.Rule != "allow:.example.com" {
		t.Errorf("after allow: %+v", d)
	}
	if d := lp.Check("evil.example.com", 443, true); d.Allow {
		t.Errorf("a file deny must beat a runtime allow: %+v", d)
	}
	writeRules(t, path, 2, `"claude.ai"`) // a reload keeps runtime rules
	if !lp.Check("example.com", 443, true).Allow {
		t.Error("runtime rule lost on reload")
	}
	if _, err := lp.Allow("1.2.3.4/8"); err == nil {
		t.Error("a bad rule was accepted")
	}
}

func TestProxyNote(t *testing.T) {
	log := &syncBuffer{}
	(&Proxy{Log: log}).Note("example.com", "added by isolagent allow until this sandbox stops")
	e := log.entries(t)
	if len(e) != 1 || e[0].Verdict != "POLICY" || e[0].Dest != "example.com" || !strings.Contains(e[0].Reason, "isolagent allow") {
		t.Errorf("log %+v", e)
	}
}

// A flavor's kits' rules hold for the gate's life: with the flavor file
// missing or edited, and a deny in either one wins.
func TestLivePolicyKitRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), config.FlavorFile)
	kits := []string{".npmjs.org", "!registry.npmjs.org", "nodejs.org"}
	lp, err := NewLivePolicy(path, kits, config.AllowRules, nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed := func(host string) bool { return lp.Check(host, 443, true).Allow }
	if !allowed("www.npmjs.org") || allowed("registry.npmjs.org") || allowed("claude.ai") {
		t.Error("with no flavor file: only the kits' rules should apply")
	}
	writeRules(t, path, 1, `"claude.ai"`, `"!nodejs.org"`, `"registry.npmjs.org"`)
	if !allowed("claude.ai") || !allowed("www.npmjs.org") {
		t.Error("the flavor's and the kits' allows should both apply")
	}
	if allowed("nodejs.org") || allowed("registry.npmjs.org") {
		t.Error("a deny in the flavor or a kit should beat an allow in the other")
	}
	os.Remove(path)
	if !allowed("www.npmjs.org") || allowed("claude.ai") {
		t.Error("after the flavor file is deleted: only the kits' rules should apply")
	}
	if _, err := NewLivePolicy(path, []string{"https://bad"}, config.AllowRules, nil); err == nil {
		t.Error("a broken kit rule should fail the start")
	}
}
