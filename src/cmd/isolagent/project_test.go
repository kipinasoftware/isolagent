package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

func TestApproveProject(t *testing.T) {
	instDir := t.TempDir()
	v1 := &config.Settings{Raw: []byte("allow = [\"example.com\"]\n")}
	approve := func(p *config.Settings, answer string) (bool, string) {
		t.Helper()
		var out strings.Builder
		ok, err := approveProject(p, "/Users/me/proj", instDir, strings.NewReader(answer), &out)
		if err != nil {
			t.Fatal(err)
		}
		return ok, out.String()
	}

	// New: shown, and a no (or just Enter) means it isn't used, nor remembered.
	if ok, out := approve(v1, "\n"); ok || !strings.Contains(out, "/Users/me/proj/.isolagent.toml is new or changed") || !strings.Contains(out, `allow = ["example.com"]`) {
		t.Errorf("declined: %v %q", ok, out)
	}
	if ok, _ := approve(v1, "y\n"); !ok {
		t.Error("yes not taken")
	}
	// Approved before and unchanged: used without asking.
	if ok, out := approve(v1, ""); !ok || out != "" {
		t.Errorf("unchanged: %v %q", ok, out)
	}
	// Changed (e.g. by the agent): asked again.
	v2 := &config.Settings{Raw: []byte("allow = [\"example.com\", \"evil.example\"]\n")}
	if ok, out := approve(v2, "n\n"); ok || !strings.Contains(out, "evil.example") {
		t.Errorf("changed: %v %q", ok, out)
	}
}

func TestRunSetup(t *testing.T) {
	var ran []string
	codes := map[string]int{"false": 1}
	run := func(h proto.SessionHeader) (int, error) {
		if h.Argv[0] != "sh" || h.Argv[1] != "-c" || !slices.Equal(h.ExtraEnv, []string{"HTTPS_PROXY=x"}) || h.User != "" {
			t.Errorf("header %+v", h)
		}
		ran = append(ran, h.Argv[2])
		if h.Argv[2] == "broken" {
			return -1, errors.New("open session: refused")
		}
		return codes[h.Argv[2]], nil
	}
	env := []string{"HTTPS_PROXY=x"}

	if err := runSetup(run, []string{"npm ci", "make deps"}, env); err != nil || !slices.Equal(ran, []string{"npm ci", "make deps"}) {
		t.Errorf("in order: %v %q", err, ran)
	}
	ran = nil
	if err := runSetup(run, []string{"true", "false", "never"}, env); err == nil || !strings.Contains(err.Error(), `"false" exited with 1`) || !slices.Equal(ran, []string{"true", "false"}) {
		t.Errorf("stops at the failure: %v %q", err, ran)
	}
	ran = nil
	if err := runSetup(run, []string{"broken"}, env); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("session error: %v", err)
	}
}
