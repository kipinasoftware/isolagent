package main

import (
	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
)

// bedrockRules are the egress rules [bedrock] adds for its sandbox: the
// region's two Bedrock hosts, the same ones the API key is injected for.
func bedrockRules(b *config.Bedrock) []string {
	if b == nil {
		return nil
	}
	return creds.Bedrock(b.Region).Hosts
}

// bedrockKey is the Bedrock API key for the guest's env, with the credential
// that makes Placeholders swap it for a placeholder and the gate add it back
// for the Bedrock hosts only. The two come together so the key can never
// reach the guest as itself. Only in API-key mode: without [bedrock], or with
// an account (role mode), the key isn't read at all.
func bedrockKey(b *config.Bedrock, run creds.Runner, getenv func(string) string, src creds.Sources) (creds.Result, []creds.Credential) {
	if b == nil || b.Account != "" {
		return creds.Result{}, nil
	}
	r := creds.BedrockKey(run, getenv, src)
	if len(r.Env) == 0 {
		return r, nil // only a note: nothing to protect
	}
	return r, []creds.Credential{creds.Bedrock(b.Region)}
}
