//go:build !windows

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDaemonEnv(t *testing.T) {
	image := []string{"PATH=/home/claude/.local/bin:/usr/bin:/usr/sbin", "HOME=/root", "https_proxy=http://proxy:3128", "LANG=C.UTF-8"}
	env := daemonEnv(image, "claude", "/home/claude", "/run/user/501")
	for _, want := range []string{
		"PATH=/home/claude/.local/bin:/usr/bin:/usr/sbin", "LANG=C.UTF-8",
		"HOME=/home/claude", "USER=claude", "XDG_RUNTIME_DIR=/run/user/501",
		"HTTPS_PROXY=http://127.0.0.1:3128", "DOCKERD_ROOTLESS_ROOTLESSKIT_DISABLE_HOST_LOOPBACK=false",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %s in %q", want, env)
		}
	}
	// The image's own proxy settings and HOME are replaced.
	for _, e := range env {
		if e == "HOME=/root" || strings.Contains(e, "proxy:3128") {
			t.Errorf("kept %s", e)
		}
	}
}

func TestDockerSessionEnv(t *testing.T) {
	got := dockerSessionEnv("/run/user/501")
	if want := []string{"DOCKER_HOST=unix:///run/user/501/docker.sock", "DOCKER_CONFIG=/run/user/501/docker"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	var cfg struct {
		Proxies map[string]map[string]string `json:"proxies"`
	}
	if err := json.Unmarshal([]byte(dockerClientConfig), &cfg); err != nil || cfg.Proxies["default"]["httpsProxy"] != "http://10.0.2.2:3129" {
		t.Errorf("client config %q: %v", dockerClientConfig, err)
	}
}
