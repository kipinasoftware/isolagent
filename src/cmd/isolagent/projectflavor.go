package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/image"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// projectFlavorSnap is a project's own flavor as approved: the folder in the
// project, and the digest and files of its snapshot.
type projectFlavorSnap struct {
	src         string
	digest      string
	files       []string
	dir         string // the new snapshot
	approvedDir string // the last approved snapshot, if any: what a change is shown against
}

// projectFlavor is the flavor a project's .isolagent.toml names (flavor =
// ".isolagent/claude-dev"), with the image it builds into, or nil when it
// names none. dirArgs is run's [dir]. This reads the file before approval,
// for the flavor's name and agent only: useProjectFlavor approves the file,
// and snapshots the folder, before anything in it is used.
func projectFlavor(dirArgs []string, home string, cfg *config.Config) (*flavor.Flavor, string, error) {
	dir := "."
	if len(dirArgs) > 0 {
		dir = dirArgs[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	workdir := instance.Workdir(abs, home)
	s, err := config.LoadSettings(filepath.Join(workdir, config.ProjectFile))
	if err != nil || s == nil || s.Flavor == "" {
		return nil, "", err
	}
	f, err := flavor.FromDir(filepath.Join(workdir, s.Flavor), cfg)
	if err != nil {
		return nil, "", fmt.Errorf("%s: flavor: %w", config.ProjectFile, err)
	}
	// Two projects can both have a claude-dev: the image name has the project's path too.
	sum := sha256.Sum256([]byte(workdir))
	return &f, filepath.Join(imagesDir(), fmt.Sprintf("%s-%x.ext4", f.Name, sum[:4])), nil
}

// useProjectFlavor approves the project's file together with its flavor, as
// a snapshot in instDir (out of the VM's reach), points the plan at that
// snapshot, and builds the image when it's missing or was built from other
// flavor content. It returns the flavor's settings. Declining stops the
// start: the project's sandbox is that flavor.
func useProjectFlavor(plan *instance.Plan, project *config.Settings, instDir, img string, a approver) (*config.Settings, error) {
	src := plan.Flavor.Dir
	if project == nil || filepath.Join(plan.Workdir, project.Flavor) != src {
		return nil, fmt.Errorf("%s changed while starting: run again", config.ProjectFile)
	}
	// The approved snapshot is replaced only on approval, so the next change
	// is shown against what you said yes to.
	snap, next := filepath.Join(instDir, "flavor"), filepath.Join(instDir, "flavor.new")
	digest, files, err := flavor.Snapshot(src, next)
	if err != nil {
		return nil, fmt.Errorf("flavor %s: %w", src, err)
	}
	// Refused before it's offered for approval; a file that doesn't load is said after it.
	if s, err := config.LoadSettings(filepath.Join(next, config.FlavorFile)); err == nil {
		if err := errors.Join(noVMSize(filepath.Join(src, config.FlavorFile), s), noOpenURLs(filepath.Join(src, config.FlavorFile), s), checkKitKeys(filepath.Join(src, config.FlavorFile), s, false)); err != nil {
			os.RemoveAll(next)
			return nil, err
		}
	}
	use, err := a.project(project, &projectFlavorSnap{src, digest, files, next, snap}, plan.Workdir, instDir)
	if err == nil && use {
		if err = os.RemoveAll(snap); err == nil {
			err = os.Rename(next, snap)
		}
	}
	if err != nil || !use {
		os.RemoveAll(next)
	}
	if err != nil {
		return nil, err
	}
	if !use {
		return nil, fmt.Errorf("not started: this project's sandbox is the flavor in %s; approve it, or run --flavor <name> for one of yours", src)
	}
	plan.Flavor.Dir, plan.Flavor.Settings = snap, filepath.Join(snap, config.FlavorFile)
	if err := ensureImage(img, snap, digest, a.in, a.out); err != nil {
		var need *imageNeeded
		if errors.As(err, &need) {
			need.Flavor, need.Project = src, plan.Workdir
		}
		return nil, err
	}
	s, err := config.LoadSettings(plan.Flavor.Settings)
	if err == nil && s != nil && s.Flavor != "" {
		err = fmt.Errorf("%s: flavor belongs in a project's %s", filepath.Join(src, config.FlavorFile), config.ProjectFile)
	}
	return s, err
}

// ensureImage builds img from the flavor snapshot dir, after asking, when
// it's missing or was built from other content: the digest it was built
// from is kept next to it, in <img>.flavor. With no in to ask on, it builds
// nothing: the image to build comes back as an *imageNeeded.
func ensureImage(img, dir, digest string, in io.Reader, out io.Writer) error {
	built, _ := os.ReadFile(img + ".flavor")
	_, err := os.Stat(img)
	missing := errors.Is(err, fs.ErrNotExist)
	if !missing && strings.TrimSpace(string(built)) == digest {
		return nil
	}
	if in == nil {
		return &imageNeeded{Image: img, Flavor: dir, Stale: !missing}
	}
	q := "This project's flavor has no image yet. Build it now (a few minutes)? [y/N] "
	if !missing {
		q = "This project's flavor changed since its image was built. Rebuild it now? [y/N] "
	}
	if !confirm(in, out, paint(useColor(out), bold, q)) {
		if missing {
			return errors.New("not started: the project's flavor has no image")
		}
		log.Print("starting with the image built from the flavor's earlier content")
		return nil
	}
	root := repoRoot()
	return buildProjectImage(img, dir, digest, filepath.Join(root, "assets/vmlinux"), filepath.Join(root, ".out/initrd.cpio"),
		filepath.Join(root, "bin/agentd"), image.VMConfig{CPUs: 4, MemoryMiB: 4096, DiskGiB: 8})
}

// buildProjectImage builds a project flavor's image from its snapshot dir,
// and records the digest it was built from next to it.
func buildProjectImage(img, dir, digest, kernel, initrd, agentd string, vm image.VMConfig) error {
	if err := buildFlavor(repoRoot(), dir, img, kernel, initrd, agentd, vm); err != nil {
		return err
	}
	return os.WriteFile(img+".flavor", []byte(digest+"\n"), 0o644) // #nosec G306 -- a content digest, not a secret
}
