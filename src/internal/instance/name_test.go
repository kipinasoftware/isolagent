package instance

import (
	"path/filepath"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/flavor"
)

func TestName(t *testing.T) {
	f := flavor.Flavor{Name: "claude-sandbox"}
	for dir, want := range map[string]string{
		"/Users/me/git/isolagent":      "claude-sandbox-isolagent",
		"/Users/me/git/My Repo (v2)/":  "claude-sandbox-My-Repo-v2",
		"/Users/me/git/feature.branch": "claude-sandbox-feature-branch",
		"/Users/me/sandbox":            "claude-sandbox-sandbox",
	} {
		if got := Name(f, dir); got != want {
			t.Errorf("Name(%q) = %q, want %q", dir, got, want)
		}
	}
	if got := EgressLog("/cfg", "claude-sandbox-x"); got != filepath.Join("/cfg", "isolagent/instances/claude-sandbox-x/egress.log") {
		t.Errorf("EgressLog = %s", got)
	}
}
