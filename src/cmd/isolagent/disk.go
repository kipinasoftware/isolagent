package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// missingImage is the error for an image that isn't built; build is the
// command that builds it.
func missingImage(image, build string) error {
	return fmt.Errorf("image %s doesn't exist: it is built, not shipped; build it with `%s`, and again after pulling a new isolagent", image, build)
}

// cloneImage makes a disposable copy of a built image for one run, next to
// it. It's a copy-on-write clone where the filesystem has them (APFS on the
// Mac, btrfs and xfs on Linux): instant, and it only takes space for what the
// run changes. Elsewhere on Linux it's a sparse copy. The image itself is
// never written to. The caller removes the clone.
//
// shortcut: a clone is left behind if isolagent is killed with SIGKILL; phase 6's prune should sweep them.
// build is the command that builds it, for the message when it's missing.
func cloneImage(image, build string) (string, error) {
	if _, err := os.Stat(image); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", missingImage(image, build)
		}
		return "", err
	}
	clone := filepath.Join(filepath.Dir(image), fmt.Sprintf(".%s.run-%d%s", filepath.Base(image), os.Getpid(), cloneSuffix))
	if err := cloneFile(image, clone); err != nil {
		return "", fmt.Errorf("clone %s: %w", image, err)
	}
	return clone, nil
}
