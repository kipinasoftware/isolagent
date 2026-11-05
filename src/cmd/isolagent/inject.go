package main

import (
	"maps"
	"slices"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
)

// injectKeys reads the credentials [inject] declares, each with the
// Credential that makes Placeholders swap it for a placeholder and the gate
// add it back for its hosts only; the two come together so a value can never
// reach the guest as itself. One that isn't found is a note, and the variable
// stays unset in the sandbox. In name order, so notes read the same every start.
func injectKeys(rules map[string]config.Inject, run creds.Runner, getenv func(string) string, src creds.Sources) (creds.Result, []creds.Credential) {
	var r creds.Result
	var cs []creds.Credential
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		k := creds.Configured(run, getenv, src, name)
		r.Env, r.Notes = append(r.Env, k.Env...), append(r.Notes, k.Notes...)
		if len(k.Env) > 0 {
			cs = append(cs, creds.Custom(name, rules[name].Hosts))
		}
	}
	return r, cs
}
