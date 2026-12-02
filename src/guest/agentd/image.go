//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// imageConfigPath is proto.ImageConfigPath; tests point it elsewhere.
var imageConfigPath = proto.ImageConfigPath

// imageDefaults fills what the host left empty in h from the settings of the
// image agentd runs from, like docker run: the image's USER, ENV, WORKDIR, and
// ENTRYPOINT + CMD. So a session that names no user runs as the image's user,
// never as root by accident. In the builder's initramfs there is no
// image.json, and h is returned as it is. Chroot sessions are left alone too:
// the defaults describe agentd's own root, not the chroot.
func imageDefaults(h proto.SessionHeader) (proto.SessionHeader, error) {
	if h.Root != "" {
		return h, nil
	}
	data, err := os.ReadFile(imageConfigPath)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	var c proto.ImageConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return h, fmt.Errorf("%s: %w", imageConfigPath, err)
	}
	if h.User == "" {
		h.User = c.User
	}
	if len(h.Env) == 0 {
		h.Env = slices.Clone(c.Env)
		if h.TTY {
			h.Env = append(h.Env, "TERM=xterm-256color")
		}
	}
	if h.Cwd == "" {
		h.Cwd = c.WorkingDir
	}
	if len(h.Argv) == 0 {
		cmd := c.Cmd
		if len(h.Cmd) > 0 {
			cmd = h.Cmd
		}
		h.Argv = append(slices.Clone(c.Entrypoint), cmd...)
	}
	return h, nil
}
