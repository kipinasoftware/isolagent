package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
)

func TestInjectKeys(t *testing.T) {
	rules := map[string]config.Inject{
		"ZED_KEY":    {Hosts: []string{"api.zed.example"}},
		"MY_API_KEY": {Hosts: []string{"api.example.com", ".internal.example"}},
		"LOST_KEY":   {Hosts: []string{"lost.example"}},
	}
	env := map[string]string{"MY_API_KEY": "my_real", "ZED_KEY": "zed_real"} // gitleaks:allow (fake test values)
	noRun := func(string, ...string) (string, error) { return "", errors.New("no store") }

	r, cs := injectKeys(rules, noRun, func(k string) string { return env[k] }, creds.Sources{})
	if !slices.Equal(r.Env, []string{"MY_API_KEY=my_real", "ZED_KEY=zed_real"}) { // gitleaks:allow (fake test values)
		t.Errorf("env %q, want both found keys in name order", r.Env)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "LOST_KEY") {
		t.Errorf("notes %q, want one about LOST_KEY", r.Notes)
	}
	if len(cs) != 2 || cs[0].Env != "MY_API_KEY" || !slices.Equal(cs[0].Hosts, rules["MY_API_KEY"].Hosts) || cs[1].Env != "ZED_KEY" {
		t.Errorf("credentials %+v, want one per found key with its hosts", cs)
	}

	if r, cs := injectKeys(nil, noRun, func(string) string { return "" }, creds.Sources{}); len(r.Env) != 0 || len(r.Notes) != 0 || len(cs) != 0 {
		t.Errorf("without [inject]: %+v %+v", r, cs)
	}
}
