package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// startDocker starts a rootless Docker daemon as the image's user, when the
// image has rootless Docker, and returns the env sessions need to use it
// (none without it). The daemon runs until the VM stops; its log is
// dockerd.log in the user's runtime dir.
func startDocker() ([]string, error) {
	script, err := exec.LookPath("dockerd-rootless.sh")
	if err != nil {
		return nil, nil
	}
	// The image's USER and ENV, as a session that names no user gets them.
	h, err := imageDefaults(proto.SessionHeader{Argv: []string{script}})
	if err != nil {
		return nil, err
	}
	if h.User == "" {
		return nil, errors.New("rootless Docker needs a non-root image user")
	}
	a, err := lookupUser("/", h.User)
	if err != nil {
		return nil, err
	}
	if a.uid == 0 {
		return nil, errors.New("rootless Docker needs a non-root image user")
	}
	uid, gid := int(a.uid), int(a.gid)
	runDir := fmt.Sprintf("/run/user/%d", uid)
	// /run/user itself is root's but open to all, as on any Linux system; MkdirAll would make it 0700.
	if err := os.Mkdir("/run/user", 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	for _, d := range []string{runDir, filepath.Join(runDir, "docker")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
		if err := os.Chown(d, uid, gid); err != nil {
			return nil, err
		}
	}
	cfg := filepath.Join(runDir, "docker", "config.json")
	if err := os.WriteFile(cfg, []byte(dockerClientConfig), 0o600); err != nil {
		return nil, err
	}
	if err := os.Chown(cfg, uid, gid); err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(filepath.Join(runDir, "dockerd.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer logf.Close()

	// shortcut: no container resource limits (--memory, --cpus): rootless dockerd
	// manages cgroups only through systemd, which the VM doesn't run. Upgrade
	// only if limits are needed: it means running systemd as init.
	cmd := exec.Command(script)
	cmd.Dir, cmd.Env = a.home, daemonEnv(h.Env, h.User, a.home, runDir)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: a.uid, Gid: a.gid, Groups: a.groups},
		Setsid:     true,
	}
	if err := startTracked(cmd, cmd.Start); err != nil {
		return nil, err
	}
	go func() { log.Printf("rootless docker exited: %v", waitTracked(cmd)) }()
	return dockerSessionEnv(runDir), nil
}
