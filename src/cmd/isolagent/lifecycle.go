package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// agentCmd is what run starts: the agent, resuming a session if asked, or
// the image's own command (zsh) for -shell.
func agentCmd(f flavor.Flavor, cont bool, session string, shell bool) ([]string, error) {
	switch {
	case shell && (cont || session != ""):
		return nil, errors.New("-shell starts zsh; it can't resume an agent session")
	case cont && session != "":
		return nil, errors.New("use -c or -s, not both")
	case shell:
		return nil, nil
	case len(f.Agent) == 0 && (cont || session != ""):
		return nil, fmt.Errorf("flavor %s has no agent to resume (an agent-neutral flavor picks one with agent = \"<kit>\")", f.Name)
	case session != "" && f.Resume == "":
		return nil, fmt.Errorf("flavor %s's agent has no way to resume a session by id (resume in its kit's [agent])", f.Name)
	case cont:
		return append(append([]string(nil), f.Agent...), f.Continue...), nil
	case session != "":
		return append(append([]string(nil), f.Agent...), f.Resume, session), nil
	}
	return f.Agent, nil
}

// resolveRunning picks the running instance a command means: args[0] as a
// directory or an instance name, else the one for cwd, else the only running
// one. A directory maps to one name per flavor in flavors; whichever is
// running counts. Otherwise the error lists what's running.
func resolveRunning(args []string, flavors []flavor.Flavor, cwd, home string, entries []instance.Entry) (instance.Entry, error) {
	var running []instance.Entry
	for _, e := range entries {
		if e.Running {
			running = append(running, e)
		}
	}
	find := func(names ...string) (instance.Entry, bool) {
		for _, e := range running {
			if slices.Contains(names, e.Name) {
				return e, true
			}
		}
		return instance.Entry{}, false
	}
	namesFor := func(dir string) []string {
		abs, _ := filepath.Abs(dir)
		var names []string
		for _, f := range flavors {
			names = append(names, instance.Name(f, instance.Workdir(abs, home)))
		}
		return names
	}
	if len(args) > 1 {
		return instance.Entry{}, errors.New("one directory or instance name at most")
	}
	// A sandbox started with --name isn't named after its folder: it's
	// found by the folder it was started for, when that's the only one of
	// the flavors asked for.
	forDir := func(dir string) (instance.Entry, bool) {
		abs, _ := filepath.Abs(dir)
		workdir := instance.Workdir(abs, home)
		var found []instance.Entry
		for _, e := range running {
			if e.Info.Workdir == workdir && slices.ContainsFunc(flavors, func(f flavor.Flavor) bool { return f.Name == e.Info.Flavor }) {
				found = append(found, e)
			}
		}
		if len(found) != 1 {
			return instance.Entry{}, false
		}
		return found[0], true
	}
	// A folder's sandbox is one named after it that was started for it: two
	// folders of the same name (~/a/app, ~/b/app) get the same instance name,
	// and a project file can pick a flavor whose name makes another
	// project's. Else it's one started for it with --name.
	byDir := func(dir string) (instance.Entry, bool) {
		abs, _ := filepath.Abs(dir)
		workdir, names := instance.Workdir(abs, home), namesFor(dir)
		for _, e := range running {
			if slices.Contains(names, e.Name) && e.Info.Workdir == workdir {
				return e, true
			}
		}
		return forDir(dir)
	}
	// A sandbox with dir's name that was started for another folder is
	// said, not picked, also when it's the only one running.
	elsewhere := func(dir string) error {
		if e, ok := find(namesFor(dir)...); ok {
			return fmt.Errorf("%s is running for %s, not %s: give its name to act on it", e.Name, e.Info.Workdir, dir)
		}
		return nil
	}
	if len(args) == 1 {
		names := []string{args[0]}
		if fi, err := os.Stat(args[0]); err == nil && fi.IsDir() {
			names = namesFor(args[0])
			if e, ok := byDir(args[0]); ok {
				return e, nil
			}
			if err := elsewhere(args[0]); err != nil {
				return instance.Entry{}, err
			}
		}
		// A name; a folder here can have a running sandbox's name too.
		if e, ok := find(args[0]); ok {
			return e, nil
		}
		return instance.Entry{}, notRunning(strings.Join(names, " or "), running)
	}
	if e, ok := byDir(cwd); ok {
		return e, nil
	}
	if err := elsewhere(cwd); err != nil {
		return instance.Entry{}, err
	}
	if len(running) == 1 {
		return running[0], nil
	}
	return instance.Entry{}, notRunning(strings.Join(namesFor(cwd), " or "), running)
}

func notRunning(name string, running []instance.Entry) error {
	msg := fmt.Sprintf("no sandbox %s running", name)
	if len(running) == 0 {
		return errors.New(msg)
	}
	msg += ". Running:"
	for _, e := range running {
		msg += "\n  " + e.Name
	}
	return errors.New(msg)
}

// psTable formats the running instances.
func psTable(entries []instance.Entry, now time.Time, w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tWORKDIR\tPID\tUP")
	for _, e := range entries {
		if e.Running {
			up := "?"
			if !e.Info.Started.IsZero() {
				up = now.Sub(e.Info.Started).Round(time.Second).String()
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", e.Name, e.Info.Workdir, e.Info.PID, up)
		}
	}
	tw.Flush()
}

// commandEnv is the setup every lifecycle command shares.
func commandEnv(name string, args []string) (*flag.FlagSet, hostEnv, *string, bool) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	setUsage(fs)
	flavorName := fs.String("flavor", "", "the sandbox flavor (default: any)")
	var env hostEnv
	var err error
	if env.home, err = os.UserHomeDir(); err == nil {
		if env.configDir, err = dataRoot(); err == nil {
			env.cfg, err = loadConfig(env.home)
		}
	}
	if err != nil {
		log.Print(err)
		return fs, env, flavorName, false
	}
	return fs, env, flavorName, true
}

// target resolves the running instance for exec and down.
func target(fs *flag.FlagSet, env hostEnv, flavorName string) (instance.Entry, error) {
	flavors, err := flavorsFor(flavorName, fs.Args(), env.home, env.cfg)
	if err != nil {
		return instance.Entry{}, err
	}
	entries, err := instance.List(env.configDir)
	if err != nil {
		return instance.Entry{}, err
	}
	cwd, _ := os.Getwd()
	return resolveRunning(fs.Args(), flavors, cwd, env.home, entries)
}

// getFlavor is flavor.Get for a name the user typed: an agent-neutral name
// is any valid one, so it must also have its folder, or a typo would pass
// as a flavor nobody has.
func getFlavor(name string, cfg *config.Config) (flavor.Flavor, error) {
	f, err := flavor.Get(name, cfg)
	if err == nil && flavor.AgentOf(name) == "" {
		if fi, serr := os.Stat(f.Dir); serr != nil || !fi.IsDir() {
			err = fmt.Errorf("no flavor %s: %s doesn't exist", name, f.Dir)
		}
	}
	return f, err
}

// flavorsFor is the named flavor, or when name is empty every flavor in
// flavors_dir and the project's own flavor, if the project in dirArgs
// (default: here) names one.
func flavorsFor(name string, dirArgs []string, home string, cfg *config.Config) ([]flavor.Flavor, error) {
	names := []string{name}
	if name == "" {
		var err error
		if names, err = flavor.Names(cfg); err != nil {
			return nil, err
		}
	}
	var out []flavor.Flavor
	for _, n := range names {
		f, err := getFlavor(n, cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if name == "" {
		// A broken project file only hides its flavor here; run reports it.
		if pf, _, err := projectFlavor(dirArgs, home, cfg); err == nil && pf != nil {
			out = append(out, *pf)
		}
	}
	return out, nil
}

// targetNamed is the running instance with exactly this name (--name).
func targetNamed(name string, env hostEnv) (instance.Entry, error) {
	entries, err := instance.List(env.configDir)
	if err != nil {
		return instance.Entry{}, err
	}
	var running []instance.Entry
	for _, e := range entries {
		if e.Running && e.Name == name {
			return e, nil
		}
		if e.Running {
			running = append(running, e)
		}
	}
	return instance.Entry{}, notRunning(name, running)
}

// cutCommand splits a command line at its first "--": what's before it is
// isolagent's, what's after is the command to run in the sandbox.
func cutCommand(args []string) (before, cmd []string, found bool) {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i], args[i+1:], true
	}
	return args, nil, false
}

// parseAround parses fs's flags from args, where they may come before or
// after one positional argument (the target), and returns that argument, if
// any. ok is false when there's more than one, or a flag doesn't parse.
func parseAround(fs *flag.FlagSet, args []string) (target []string, ok bool) {
	if fs.Parse(args) != nil {
		return nil, false
	}
	if rest := fs.Args(); len(rest) > 0 {
		target = rest[:1]
		if fs.Parse(rest[1:]) != nil || fs.NArg() > 0 {
			return nil, false
		}
	}
	return target, true
}

// envFlags collects repeated --env KEY=value flags.
type envFlags []string

func (e *envFlags) String() string { return strings.Join(*e, " ") }
func (e *envFlags) Set(s string) error {
	k, _, ok := strings.Cut(s, "=")
	if !ok || !envName.MatchString(k) {
		return fmt.Errorf("want KEY=value, with a name of letters, digits and _")
	}
	*e = append(*e, s)
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// exitOwnFailure is exec --no-tty's exit code when isolagent, not the
// command, failed (no such sandbox, the command not found, the session
// broke off): the code docker run uses for the same, so a caller can tell
// it from the command's own. Signals that stop it give 128 + the signal.
const exitOwnFailure = 125

// execShell opens another session in a running sandbox: a second terminal
// (zsh, or the command after --), or with --no-tty a command on the caller's
// own stdin, stdout and stderr, for a program to drive:
// isolagent exec [--name n | dir|name] [--no-tty] [--cwd path] [--env K=V]... [-- cmd [args...]]
func execShell(args []string) int {
	before, argv, hasCmd := cutCommand(args)
	// Known before parsing, so that even a usage error gives a --no-tty
	// caller exitOwnFailure rather than a code its command could have exited with.
	failed, usage := 1, 2
	if slices.ContainsFunc(before, func(a string) bool {
		return strings.TrimLeft(a, "-") == "no-tty" || strings.TrimLeft(a, "-") == "no-tty=true"
	}) {
		failed, usage = exitOwnFailure, exitOwnFailure
	}
	fs, env, flavorName, ok := commandEnv("exec", before)
	if !ok {
		return failed
	}
	if failed == exitOwnFailure {
		fs.Init("exec", flag.ContinueOnError) // flag errors come back to parseAround instead of exiting 2
	}
	name := fs.String("name", "", "the sandbox's `name`, as given to --name when it was started")
	noTTY := fs.Bool("no-tty", false, "no terminal: the command's stdin, stdout and stderr are this process's, and its exit code too")
	cwd := fs.String("cwd", "", "the directory in the sandbox to run in (default: the project's)")
	var envs envFlags
	fs.Var(&envs, "env", "`KEY=value` for the command; repeatable. Not for names isolagent sets itself (the proxy, credentials)")
	targetArgs, ok := parseAround(fs, before)
	switch {
	case !ok || *name != "" && len(targetArgs) > 0:
		log.Print("one sandbox at most: a directory, a name, or --name")
		return usage
	case hasCmd && len(argv) == 0, *noTTY && !hasCmd:
		log.Print("--no-tty needs a command: isolagent exec --no-tty -- cmd [args...]")
		return usage
	case *cwd != "" && !filepath.IsAbs(*cwd):
		log.Printf("--cwd %s: want an absolute path in the sandbox", *cwd)
		return usage
	}
	var e instance.Entry
	var err error
	if *name != "" {
		e, err = targetNamed(*name, env)
	} else {
		_ = fs.Parse(targetArgs)
		e, err = target(fs, env, *flavorName)
	}
	if err != nil {
		log.Print(err)
		return failed
	}
	sock, err := instance.SocketPath(e.Name)
	if err != nil {
		log.Print(err)
		return failed
	}
	if err := openDiag(e.Dir, false); err != nil {
		log.Printf("supervisor log: %v", err)
	}
	h := proto.SessionHeader{Argv: []string{"zsh"}, Cwd: *cwd, ExtraEnv: envs}
	if hasCmd {
		h.Argv = argv
	}
	if *noTTY {
		code, err := runPipes(joinDial(sock), h)
		if code = joinReport(e.Dir, code, err); err != nil || code < 0 {
			return exitOwnFailure
		}
		return code
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		log.Print("isolagent needs a terminal on stdin (exec --no-tty -- cmd runs a command without one)")
		return 1
	}
	code, err := runShell(joinDial(sock), fd, h, nil)
	return joinReport(e.Dir, code, err)
}

// psEntry is one running sandbox in ps --json.
type psEntry struct {
	Name         string               `json:"name"`
	Flavor       string               `json:"flavor"`
	Workdir      string               `json:"workdir"`
	GuestWorkdir string               `json:"guest_workdir,omitempty"`
	Shares       []instance.ShareInfo `json:"shares"`
	PID          int                  `json:"pid"`
	Started      time.Time            `json:"started"`
	// The VM's size; absent for a sandbox an older isolagent started.
	CPUs      uint       `json:"cpus,omitempty"`
	MemoryMiB uint64     `json:"memory_mib,omitempty"`
	Ports     []portPair `json:"ports"`
	// Sessions is null when the supervisor doesn't say: it's still starting,
	// or it was started by an older isolagent.
	Sessions *int `json:"sessions"`
}

// psEntries is what ps --json prints: the running instances, each with what
// its supervisor reports through status.
func psEntries(entries []instance.Entry, status func(name string) (controlStatus, error)) []psEntry {
	out := []psEntry{}
	for _, e := range entries {
		if !e.Running {
			continue
		}
		p := psEntry{Name: e.Name, Flavor: e.Info.Flavor, Workdir: e.Info.Workdir, GuestWorkdir: e.Info.GuestWorkdir,
			Shares: e.Info.Shares, PID: e.Info.PID, Started: e.Info.Started, CPUs: e.Info.CPUs, MemoryMiB: e.Info.MemoryMiB, Ports: []portPair{}}
		if p.Shares == nil {
			p.Shares = []instance.ShareInfo{}
		}
		out = append(out, p)
	}
	// Asked all at once: each can take status's whole timeout to answer.
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() {
			if st, err := status(out[i].Name); err == nil {
				out[i].Sessions = &st.Sessions
				if st.Ports != nil {
					out[i].Ports = st.Ports
				}
			}
		})
	}
	wg.Wait()
	return out
}

// printJSON writes v to stdout, indented, for the commands with --json.
func printJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // a diff line keeps its > and &
	if err := enc.Encode(v); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

// ps lists running sandboxes.
func ps(args []string) int {
	fs, env, _, ok := commandEnv("ps", args)
	if !ok {
		return 1
	}
	asJSON := fs.Bool("json", false, "print a JSON array: name, flavor, workdir, shares, pid, started, published ports, open sessions")
	_ = fs.Parse(args)
	entries, err := instance.List(env.configDir)
	if err != nil {
		log.Print(err)
		return 1
	}
	if *asJSON {
		return printJSON(psEntries(entries, func(name string) (controlStatus, error) {
			sock, err := instance.SocketPath(name)
			if err != nil {
				return controlStatus{}, err
			}
			return requestStatus(sock, 2*time.Second)
		}))
	}
	psTable(entries, time.Now(), os.Stdout)
	return 0
}

// down stops a running sandbox, as closing its first terminal would:
// isolagent down [dir|name]
func down(args []string) int {
	fs, env, flavorName, ok := commandEnv("down", args)
	if !ok {
		return 1
	}
	_ = fs.Parse(args)
	e, err := target(fs, env, *flavorName)
	if err != nil {
		log.Print(err)
		return 1
	}
	sock, err := instance.SocketPath(e.Name)
	if err == nil {
		err = requestDown(sock)
	}
	if err != nil {
		log.Printf("stop %s: %v", e.Name, err)
		return 1
	}
	fmt.Printf("stopping %s\n", e.Name)
	return 0
}

// prune removes what crashed or killed sandboxes left behind: stale instance
// files and sockets, image clones, and (on Linux) VM socket directories whose
// isolagent process is gone.
func prune(args []string) int {
	fs, env, _, ok := commandEnv("prune", args)
	if !ok {
		return 1
	}
	_ = fs.Parse(args)
	names, err := instance.PruneStale(env.configDir)
	if err != nil {
		log.Print(err)
		return 1
	}
	for _, n := range names {
		fmt.Printf("removed stale files of %s\n", n)
	}
	clones, err := instance.OrphanClones(imagesDir())
	if err != nil {
		log.Print(err)
		return 1
	}
	for _, c := range clones {
		if err := os.Remove(c); err != nil {
			log.Print(err)
			continue
		}
		fmt.Printf("removed orphan image clone %s\n", c)
	}
	dirs, err := instance.OrphanVMDirs(os.TempDir())
	if err != nil {
		log.Print(err)
		return 1
	}
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			log.Print(err)
			continue
		}
		fmt.Printf("removed leftover VM directory %s\n", d)
	}
	if len(names)+len(clones)+len(dirs) == 0 {
		fmt.Println("nothing to prune")
	}
	return 0
}

// clean deletes a flavor's image and its persistent state (Claude's login and
// history), after asking: isolagent clean [-flavor name] [-y]. Inside a
// project with its own flavor, and no --flavor, it's that project's image.
func clean(args []string) int {
	fs, env, flavorName, ok := commandEnv("clean", args)
	if !ok {
		return 1
	}
	yes := fs.Bool("y", false, "don't ask")
	_ = fs.Parse(args)
	entries, err := instance.List(env.configDir)
	if err != nil {
		log.Print(err)
		return 1
	}
	targets, note, err := cleanPlan(*flavorName, ".", env.home, env.configDir, imagesDir(), env.cfg, entries)
	if note != "" {
		fmt.Println(note)
	}
	if err != nil {
		log.Print(err)
		return 1
	}
	if len(targets) == 0 {
		fmt.Println("nothing to delete")
		return 0
	}
	fmt.Println("This deletes:")
	for _, t := range targets {
		fmt.Println("  " + t)
	}
	if !*yes && !confirm(os.Stdin, os.Stdout, "Delete them? [y/N] ") {
		fmt.Println("nothing deleted")
		return 1
	}
	for _, t := range targets {
		if err := os.RemoveAll(t); err != nil {
			log.Print(err)
			return 1
		}
	}
	fmt.Println("deleted")
	return 0
}

// confirm asks a yes/no question; only y or yes counts as yes.
func confirm(r io.Reader, w io.Writer, question string) bool {
	fmt.Fprint(w, question)
	answer, _ := bufio.NewReader(r).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(answer))
	return a == "y" || a == "yes"
}

// cleanPlan is what clean deletes, of what exists: one of your flavors'
// image and agent state (flavorName, default claude-sandbox: clean deletes
// one flavor at a time, never "any"), or, with no flavorName in a project
// dir with its own flavor, that project's image and the digest next to it.
// A project flavor's agent state is <agent>-sandbox's, which other projects
// use too, so it's kept, and note says so. It's an error while a sandbox
// using what would be deleted runs.
func cleanPlan(flavorName, dir, home, configDir, imagesDir string, cfg *config.Config, entries []instance.Entry) (targets []string, note string, err error) {
	var candidates []string
	var busy func(instance.Entry) bool
	if flavorName == "" {
		pf, img, err := projectFlavor([]string{dir}, home, cfg)
		if err != nil {
			return nil, "", err
		}
		if pf != nil {
			abs, err := filepath.Abs(dir)
			if err != nil {
				return nil, "", err
			}
			name := instance.Name(*pf, instance.Workdir(abs, home))
			img = filepath.Join(imagesDir, filepath.Base(img))
			candidates = []string{img, img + ".flavor"}
			workdir := instance.Workdir(abs, home)
			// Its own name, or one given with --name for the same folder.
			busy = func(e instance.Entry) bool {
				return e.Name == name || e.Info.Flavor == pf.Name && e.Info.Workdir == workdir
			}
			note = fmt.Sprintf("This project's flavor %s shares its agent state (login, sessions) with %s and other projects: kept (isolagent clean --flavor %s deletes it).", pf.Name, pf.State, pf.State)
		}
		flavorName = "claude-sandbox"
	}
	if candidates == nil {
		f, err := flavor.Get(flavorName, cfg)
		if err != nil {
			return nil, "", err
		}
		candidates = []string{filepath.Join(imagesDir, f.Name+".ext4"), filepath.Join(configDir, "isolagent", "state", f.Name)}
		busy = func(e instance.Entry) bool { return e.Info.Flavor == f.Name }
	}
	for _, e := range entries {
		if e.Running && busy(e) {
			return nil, note, fmt.Errorf("%s is running: stop it first (isolagent down %s)", e.Name, e.Name)
		}
	}
	for _, c := range candidates {
		if _, err := os.Lstat(c); err == nil {
			targets = append(targets, c)
		}
	}
	return targets, note, nil
}

// allowArgs splits allow's arguments: [dir|name] <host>, or with save
// [dir|name] [<host>].
func allowArgs(args []string, save bool) (target []string, host string, err error) {
	switch {
	case save && len(args) <= 1:
		return args, "", nil
	case !save && len(args) == 1:
		return nil, args[0], nil
	case len(args) == 2:
		return args[:1], args[1], nil
	}
	return nil, "", errors.New("usage: isolagent allow [dir|name] <host>, or isolagent allow --save [dir|name] [<host>]")
}

// allow lets one running sandbox reach a host until it stops, without
// touching the shared rules file: isolagent allow [dir|name] <host>. With
// --save, the rules allow added to the sandbox go into its project's
// .isolagent.toml, so the next start has them too (after you approve it).
func allow(args []string) int {
	fs, env, flavorName, ok := commandEnv("allow", args)
	if !ok {
		return 1
	}
	save := fs.Bool("save", false, "also write the hosts allowed in this sandbox to its project's "+config.ProjectFile)
	_ = fs.Parse(args)
	targetArgs, host, err := allowArgs(fs.Args(), *save)
	if err != nil {
		log.Print(err)
		return 2
	}
	_ = fs.Parse(targetArgs)
	e, err := target(fs, env, *flavorName)
	if err != nil {
		log.Print(err)
		return 1
	}
	sock, err := instance.SocketPath(e.Name)
	if err != nil {
		log.Print(err)
		return 1
	}
	if host != "" {
		rule, err := requestAllow(sock, host)
		if err != nil {
			log.Printf("allow %s in %s: %v", host, e.Name, err)
			return 1
		}
		fmt.Printf("%s may now reach %s until it stops\n", e.Name, rule)
	}
	if !*save {
		return 0
	}
	rules, err := requestAllowed(sock)
	if err != nil {
		log.Printf("allowed rules of %s: %v", e.Name, err)
		return 1
	}
	path := filepath.Join(e.Info.Workdir, config.ProjectFile)
	added, err := saveAllows(path, rules)
	if err != nil {
		log.Print(err)
		return 1
	}
	if len(added) == 0 {
		fmt.Printf("nothing to save: %s has every host allowed in %s\n", path, e.Name)
		return 0
	}
	fmt.Printf("added to %s: %s\nthe next start shows the change and asks you to approve it\n", path, strings.Join(added, ", "))
	return 0
}

// portSpecs collects repeated -p flags.
type portSpecs []string

func (p *portSpecs) String() string { return strings.Join(*p, ",") }
func (p *portSpecs) Set(s string) error {
	if _, err := expandPublish(s); err != nil {
		return err
	}
	*p = append(*p, s)
	return nil
}

// unpublishSpecs collects repeated --rm flags.
type unpublishSpecs []string

func (u *unpublishSpecs) String() string { return strings.Join(*u, ",") }
func (u *unpublishSpecs) Set(s string) error {
	if _, _, err := portRange(s); err != nil {
		return fmt.Errorf("want a published host port, or <first>-<last>")
	}
	*u = append(*u, s)
	return nil
}

// ports publishes ports of a running sandbox on the Mac's 127.0.0.1 until it
// stops or --rm takes them back, and lists them:
// isolagent ports [dir|name] [-p mac:guest]... [--rm port]...
func ports(args []string) int {
	fs, env, flavorName, ok := commandEnv("ports", args)
	if !ok {
		return 1
	}
	var specs portSpecs
	fs.Var(&specs, "p", "publish `host:guest` (or one port for both; or a range, 41000-41009); repeatable")
	var remove unpublishSpecs
	fs.Var(&remove, "rm", "stop publishing this `host port` (or range, 41000-41009); repeatable")
	targetArgs, ok := parseAround(fs, args)
	if !ok {
		log.Print("usage: isolagent ports [dir|name] [-p host:guest]... [--rm port]...")
		return 2
	}
	_ = fs.Parse(targetArgs)
	e, err := target(fs, env, *flavorName)
	if err != nil {
		log.Print(err)
		return 1
	}
	sock, err := instance.SocketPath(e.Name)
	if err != nil {
		log.Print(err)
		return 1
	}
	list, err := requestPorts(sock, specs, remove...)
	if err != nil {
		log.Printf("ports in %s: %v", e.Name, err)
		return 1
	}
	if len(list) == 0 {
		fmt.Printf("%s publishes no ports\n", e.Name)
	}
	for _, l := range list {
		fmt.Println(l)
	}
	return 0
}
