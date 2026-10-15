package main

import (
	"errors"
	"path/filepath"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// planFor decides what a shell run shares from the Mac. Without an image
// there's nothing to share (the bare initrd has no agent); with one, the
// project is args[0] or the current directory.
func planFor(image string, args []string, home, configDir string, cfg *config.Config) (*instance.Plan, error) {
	switch {
	case image == "" && len(args) > 0:
		return nil, errors.New("a project directory needs -image: the bare initrd shares nothing")
	case image == "":
		return nil, nil
	case len(args) > 1:
		return nil, errors.New("one project directory at most")
	}
	f, err := flavor.ForImage(image, cfg)
	if err != nil {
		return nil, err
	}
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	return instance.NewPlan(dir, home, filepath.Join(configDir, "isolagent", "state"), f)
}
