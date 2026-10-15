package proto

import (
	"slices"
	"testing"
)

func TestProxyEnv(t *testing.T) {
	env := ProxyEnv()
	for _, want := range []string{"HTTP_PROXY=http://127.0.0.1:3128", "HTTPS_PROXY=http://127.0.0.1:3128", "http_proxy=http://127.0.0.1:3128", "https_proxy=http://127.0.0.1:3128"} {
		if !slices.Contains(env, want) {
			t.Errorf("ProxyEnv lacks %q: %q", want, env)
		}
	}
	env[0] = "changed"
	if ProxyEnv()[0] == "changed" {
		t.Error("ProxyEnv shares its slice between calls")
	}
}
