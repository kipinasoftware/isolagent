//go:build !windows

package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// The egress gate, as rootless Docker sees it. The daemon stays in the VM's
// own network namespace (rootlesskit's --detach-netns, Docker's default since
// 26), so it reaches agentd's proxy listener directly. Containers and builds
// live in rootlesskit's namespace, where slirp4netns maps 10.0.2.2 to the
// VM's loopback (with host loopback enabled, see daemonEnv). They get the
// listener without credential injection (proto.ContainerProxyAddr): a
// container doesn't trust isolagent's CA, so an intercepted connection would
// fail its certificate check, and it holds no placeholders to swap anyway.
const (
	daemonProxy    = "http://" + proto.ProxyAddr
	containerProxy = "http://10.0.2.2:3129" // proto.ContainerProxyAddr, as slirp4netns shows the VM
)

// daemonEnv is the env dockerd-rootless.sh runs with: the image's env, the
// user's own HOME and runtime dir, the proxy for pulls, and slirp4netns with
// host loopback, so containers reach the proxy at 10.0.2.2 (rootlesskit hides
// the host's loopback by default). Containers reach only what the agent
// itself can: the gate, and the ports agentd listens on.
func daemonEnv(imageEnv []string, user, home, runDir string) []string {
	env := slices.DeleteFunc(slices.Clone(imageEnv), func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		return slices.Contains([]string{"HOME", "USER", "XDG_RUNTIME_DIR"}, k) || strings.HasSuffix(strings.ToUpper(k), "_PROXY")
	})
	return append(env,
		"HOME="+home, "USER="+user, "XDG_RUNTIME_DIR="+runDir,
		"HTTP_PROXY="+daemonProxy, "HTTPS_PROXY="+daemonProxy, "NO_PROXY=localhost,127.0.0.1",
		"DOCKERD_ROOTLESS_ROOTLESSKIT_NET=slirp4netns",
		"DOCKERD_ROOTLESS_ROOTLESSKIT_DISABLE_HOST_LOOPBACK=false",
	)
}

// dockerClientConfig makes the docker CLI hand the proxy to containers and
// builds (RUN apt-get …), which otherwise have no way out.
var dockerClientConfig = fmt.Sprintf(`{"proxies":{"default":{"httpProxy":%q,"httpsProxy":%q,"noProxy":"localhost,127.0.0.1"}}}`+"\n", containerProxy, containerProxy)

// dockerSessionEnv is what sessions need to use the daemon: its socket, and
// the CLI config above, kept in the runtime dir so the image's home is left alone.
func dockerSessionEnv(runDir string) []string {
	return []string{"DOCKER_HOST=unix://" + runDir + "/docker.sock", "DOCKER_CONFIG=" + runDir + "/docker"}
}
