package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/image"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// projectReview is a project's file as it is now, with its own flavor
// snapshotted when it names one: what approve and build --project decide on.
type projectReview struct {
	workdir  string
	settings *config.Settings
	flavor   *flavor.Flavor     // nil: the file names none
	snap     *projectFlavorSnap // the flavor's snapshot, in a temporary folder
	image    string             // the image the flavor builds into
	cleanup  func()
}

// reviewProject reads the project file of dirArgs (default: here) and
// snapshots its flavor. The caller calls cleanup.
func reviewProject(dirArgs []string, env hostEnv) (*projectReview, error) {
	dir := "."
	if len(dirArgs) > 0 {
		dir = dirArgs[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	r := &projectReview{workdir: instance.Workdir(abs, env.home), cleanup: func() {}}
	if r.settings, err = config.LoadSettings(filepath.Join(r.workdir, config.ProjectFile)); err != nil {
		return nil, err
	}
	if r.settings == nil {
		return nil, fmt.Errorf("%w in %s", errNoProjectFile, r.workdir)
	}
	if r.flavor, r.image, err = projectFlavor(dirArgs, env.home, env.cfg); err != nil || r.flavor == nil {
		return r, err
	}
	tmp, err := os.MkdirTemp("", "isolagent-flavor-")
	if err != nil {
		return nil, err
	}
	r.cleanup = func() { os.RemoveAll(tmp) }
	snap := filepath.Join(tmp, r.flavor.Name) // named as the flavor: a build checks the folder's name
	digest, files, err := flavor.Snapshot(r.flavor.Dir, snap)
	if err != nil {
		r.cleanup()
		return nil, fmt.Errorf("flavor %s: %w", r.flavor.Dir, err)
	}
	r.snap = &projectFlavorSnap{src: r.flavor.Dir, digest: digest, files: files, dir: snap}
	return r, nil
}

// approve records that a project's .isolagent.toml, and the flavor it names,
// may be used: the way to say yes without a terminal prompt, for the content
// whose hash a start reported (up's exit code exitNeedsApproval). The
// approval is of that content; if the file has changed since, nothing is
// recorded. Without --hash it shows what there is to approve, and its hash.
//
//	isolagent approve [--json] [--hash sha256] [dir]
func approve(args []string) int {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	setUsage(fs)
	hash := fs.String("hash", "", "approve the content with this `sha256`, as a start or approve itself reported it")
	asJSON := fs.Bool("json", false, "print what there is to approve as one JSON object")
	dirArgs, ok := parseAround(fs, args)
	if !ok {
		log.Print("one project directory at most")
		return 2
	}
	env, err := readHostEnv()
	if err != nil {
		log.Print(err)
		return 1
	}
	r, err := reviewProject(dirArgs, env)
	if err != nil {
		log.Print(err)
		return 1
	}
	defer r.cleanup()
	shared := sharedApprovals(env.configDir)
	// With a flavor of its own, a start hashes the file and the flavor
	// together; started with --flavor, the file alone. Either can be approved.
	current, plain := projectHash(r.settings, r.snap), projectHash(r.settings, nil)
	file := filepath.Join(r.workdir, config.ProjectFile)
	if *hash != "" && (*hash == current || *hash == plain) {
		if err := recordApproval(shared, *hash, r.settings.Raw); err != nil {
			log.Print(err)
			return 1
		}
		fmt.Printf("approved %s\n", file)
		return 0
	}
	if *hash != "" {
		log.Printf("%s isn't the content with that hash any more: nothing approved. As it is now:", file)
	} else if _, err := os.Stat(filepath.Join(shared, current)); err == nil {
		fmt.Printf("%s is approved as it is (%s)\n", file, current)
		return 0
	}
	// No sandbox is named here, so there's no earlier approval to compare
	// with: all of it is shown.
	need, err := approvalRequest(r.settings, r.snap, r.workdir, filepath.Join(os.TempDir(), "isolagent-no-instance"), current)
	if err != nil {
		log.Print(err)
		return 1
	}
	if *asJSON {
		printJSON(need)
		return exitNeedsApproval
	}
	out := os.Stdout
	c := useColor(out)
	fmt.Fprintf(out, "%s\n----\n", paint(c, bold, need.File))
	printDiff(out, c, need.Diff)
	fmt.Fprintln(out, "----")
	if need.Flavor != "" {
		fmt.Fprintf(out, "%s %s\n----\n", paint(c, yellow, "With the flavor it names, which builds the sandbox's image:"), paint(c, bold, need.Flavor))
		printDiff(out, c, need.FlavorDiff)
		fmt.Fprintln(out, "----")
	}
	fmt.Fprintf(out, "To approve this content: isolagent approve --hash %s %s\n", need.Hash, r.workdir)
	return exitNeedsApproval
}

var errNoProjectFile = errors.New("no " + config.ProjectFile)

// buildProject builds the image of a project's own flavor (build --project),
// from a snapshot of the flavor as it is now, which must be approved: on the
// terminal for the project's sandbox (the one called name, if given), or with
// isolagent approve. It asks nothing; an unapproved flavor is an *approvalNeeded.
func buildProject(dirArgs []string, name string, env hostEnv, kernel, initrd, agentd string, vm image.VMConfig) error {
	r, err := reviewProject(dirArgs, env)
	if err != nil {
		return err
	}
	defer r.cleanup()
	if r.flavor == nil {
		return fmt.Errorf("%s names no flavor of its own (flavor = \".isolagent/<name>\"): build one of yours with isolagent build <flavor>", filepath.Join(r.workdir, config.ProjectFile))
	}
	if name == "" {
		name = instance.Name(*r.flavor, r.workdir)
	}
	instDir := instance.Dir(env.configDir, name)
	if err := os.MkdirAll(instDir, 0o700); err != nil {
		return err
	}
	r.snap.approvedDir = filepath.Join(instDir, "flavor")
	a := approver{out: io.Discard, shared: sharedApprovals(env.configDir)}
	if _, err := a.project(r.settings, r.snap, r.workdir, instDir); err != nil {
		return err
	}
	return buildProjectImage(r.image, r.snap.dir, r.snap.digest, kernel, initrd, agentd, vm)
}

// flavorEntry is one flavor in isolagent flavors.
type flavorEntry struct {
	Name    string `json:"name"`
	Agent   string `json:"agent"`   // claude, opencode or cursor; for an agent-neutral flavor its agent kit, or empty
	Dir     string `json:"dir"`     // the flavor's folder: Dockerfile, isolagent.toml
	Project bool   `json:"project"` // the project's own, from its .isolagent.toml
	Image   string `json:"image"`
	// ImageBuilt: the image file exists. ImageStale: it was built before the
	// flavor's files last changed (a project's flavor: from other content).
	ImageBuilt  bool   `json:"image_built"`
	ImageStale  bool   `json:"image_stale"`
	ModelAccess string `json:"model_access"` // subscription, bedrock or vertex; empty when its settings can't be read
	// The size of a VM started without --cpus and --mem: the flavor's own, else
	// config.toml's. Left out when the flavor's settings can't be read.
	CPUs      uint   `json:"cpus,omitempty"`
	MemoryMiB uint64 `json:"memory_mib,omitempty"`
}

// flavorEntries lists the flavors in flavors_dir, then the own flavor of the
// project in dirArgs (default: here) when it names one. A project file or
// flavor that can't be read is returned as the error, next to the rest.
func flavorEntries(dirArgs []string, env hostEnv, imagesDir string) ([]flavorEntry, error) {
	names, err := flavor.Names(env.cfg)
	if err != nil {
		return nil, err
	}
	// fromSettings fills in what the flavor's settings file decides, read
	// once. One that can't be read, or a project's flavor that sets the size,
	// leaves the size unknown: a start would fail.
	fromSettings := func(e *flavorEntry, settings string, project *config.Settings) {
		s, err := config.LoadSettings(settings)
		if err != nil {
			return
		}
		if _, choice, _, err := modelAccess(env.cfg, s, project); err == nil {
			e.ModelAccess = choice
		}
		if e.Agent == "" && s != nil {
			e.Agent = s.AgentKit
		}
		if e.Project && noVMSize(settings, s) != nil {
			return
		}
		e.CPUs, e.MemoryMiB = env.cfg.CPUs, env.cfg.MemoryMiB
		if s != nil && s.CPUs != 0 {
			e.CPUs = s.CPUs
		}
		if s != nil && s.MemoryMiB != 0 {
			e.MemoryMiB = s.MemoryMiB
		}
	}
	out := []flavorEntry{}
	for _, n := range names {
		f, err := flavor.Get(n, env.cfg)
		if err != nil {
			continue
		}
		e := flavorEntry{Name: f.Name, Agent: agentOf(f.Name), Dir: f.Dir, Image: filepath.Join(imagesDir, f.Name+".ext4")}
		fromSettings(&e, f.Settings, nil)
		if fi, err := os.Stat(e.Image); err == nil {
			e.ImageBuilt, e.ImageStale = true, changedSince(f.Dir, fi.ModTime())
		}
		out = append(out, e)
	}
	r, err := reviewProject(dirArgs, env)
	if err != nil {
		if errors.Is(err, errNoProjectFile) {
			err = nil // most folders have none
		}
		return out, err
	}
	defer r.cleanup()
	if r.flavor == nil {
		return out, nil
	}
	e := flavorEntry{Name: r.flavor.Name, Agent: agentOf(r.flavor.Name), Dir: r.flavor.Dir, Project: true,
		Image: filepath.Join(imagesDir, filepath.Base(r.image))}
	fromSettings(&e, filepath.Join(r.snap.dir, config.FlavorFile), r.settings)
	if _, err := os.Stat(e.Image); err == nil {
		built, _ := os.ReadFile(e.Image + ".flavor")
		e.ImageBuilt, e.ImageStale = true, strings.TrimSpace(string(built)) != r.snap.digest
	}
	return append(out, e), nil
}

// agentOf is the built-in agent a flavor's name starts with, or "" for an
// agent-neutral flavor (whose agent, if any, is a kit).
func agentOf(flavorName string) string { return flavor.AgentOf(flavorName) }

// changedSince says whether a file in the flavor folder dir changed after t,
// the time its image was built. The settings file doesn't count: it's read
// on the host at every start, and isn't part of the image.
func changedSince(dir string, t time.Time) bool {
	changed := false
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == filepath.Join(dir, config.FlavorFile) {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(t) {
			changed = true
			return filepath.SkipAll
		}
		return nil
	})
	return changed
}

// flavors lists the flavors a sandbox can be started with: those in
// flavors_dir, and the project's own: isolagent flavors [--json] [dir]
func flavors(args []string) int {
	fs := flag.NewFlagSet("flavors", flag.ExitOnError)
	setUsage(fs)
	asJSON := fs.Bool("json", false, "print a JSON array: name, agent, dir, image, image_built, image_stale, model_access")
	dirArgs, ok := parseAround(fs, args)
	if !ok {
		log.Print("one project directory at most")
		return 2
	}
	env, err := readHostEnv()
	if err != nil {
		log.Print(err)
		return 1
	}
	entries, err := flavorEntries(dirArgs, env, imagesDir())
	if err != nil {
		log.Print(err) // the project's flavor; the others are still listed
		if entries == nil {
			return 1
		}
	}
	if *asJSON {
		return max(printJSON(entries), exitIf(err))
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tAGENT\tIMAGE\tMODEL ACCESS\tCPUS\tMEMORY\tDIR")
	for _, e := range entries {
		img := "not built"
		switch {
		case e.ImageStale:
			img = "stale"
		case e.ImageBuilt:
			img = "built"
		}
		cpus, mem := "?", "?"
		if e.CPUs != 0 {
			cpus, mem = fmt.Sprint(e.CPUs), fmt.Sprintf("%d MiB", e.MemoryMiB)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.Agent, img, cmp.Or(e.ModelAccess, "?"), cpus, mem, e.Dir)
	}
	tw.Flush()
	return exitIf(err)
}

func exitIf(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

// reportNeeded prints an error from a command that never asks, as JSON when
// asked, and returns the exit code that says what the caller has to do.
func reportNeeded(err error, asJSON bool) int {
	log.Print(err)
	var a *approvalNeeded
	var i *imageNeeded
	switch {
	case errors.As(err, &a):
		if asJSON {
			printJSON(upFailure{Error: err.Error(), Approval: a})
		}
		return exitNeedsApproval
	case errors.As(err, &i):
		if asJSON {
			printJSON(upFailure{Error: err.Error(), Image: i})
		}
		return exitNeedsImage
	}
	if asJSON {
		printJSON(upFailure{Error: err.Error()})
	}
	return 1
}
