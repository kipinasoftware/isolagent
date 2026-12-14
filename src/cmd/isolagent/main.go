// isolagent runs coding agents in microVMs. Commands so far:
//
//	isolagent run [-c | -s id | -shell] [dir]  the flavor's agent (Claude Code) in a sandbox for dir (default: here);
//	                                   a second run for the same dir joins the running sandbox
//	isolagent up [--name n] [--json] [dir]  the same sandbox without a terminal or a first session, until down
//	isolagent exec [dir|name] [-- cmd]  a second terminal (zsh) into a running sandbox; with --no-tty,
//	                                   cmd on the caller's stdin, stdout and stderr
//	isolagent ps | down [dir|name] | prune | clean [-y]   list, stop, tidy up, delete image and state
//	isolagent allow [dir|name] <host>   let one running sandbox reach host until it stops
//	isolagent ports [dir|name] [-p host:guest]... [--rm port]...  publish sandbox ports on the Mac's 127.0.0.1, and list them
//	isolagent shell [-image file [dir]] an interactive shell in a fresh VM, thrown away on exit;
//	                                   with an image, dir (default: here) is shared as /work
//	isolagent build <flavor>            build a flavor's Dockerfile into an image, without Docker
//	isolagent flavors [dir]             the flavors, and whether their images are built
//	isolagent approve [dir] --hash h    approve a project's .isolagent.toml without a prompt
//	isolagent egress-log [-summary] [dir] follow a sandbox's egress log, or summarize it
//	isolagent logs [-console] [-prev] [-f] [dir|name]  a sandbox's supervisor or guest console log
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/creds"
	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("isolagent: ")
	switch {
	case len(os.Args) >= 2 && (os.Args[1] == "help" || os.Args[1] == "-h" || os.Args[1] == "--help"):
		topUsage(os.Stdout)
		os.Exit(0)
	case len(os.Args) >= 2 && (os.Args[1] == "--version" || os.Args[1] == "-version"):
		fmt.Println("isolagent", version())
		os.Exit(0)
	case len(os.Args) >= 2 && os.Args[1] == "shell":
		os.Exit(shell(os.Args[2:]))
	case len(os.Args) >= 2 && os.Args[1] == "run":
		os.Exit(run(os.Args[2:]))
	case len(os.Args) >= 2 && os.Args[1] == "build":
		os.Exit(imageBuild(os.Args[2:]))
	case len(os.Args) >= 2 && os.Args[1] == "egress-log":
		os.Exit(egressLog(os.Args[2:]))
	case len(os.Args) >= 2:
		if cmd, ok := map[string]func([]string) int{"init": initCmd, "exec": execShell, "ps": ps, "down": down, "allow": allow, "ports": ports, "logs": logs, "top": top, "prune": prune, "clean": clean,
			"up": up, superviseCmd: supervise, "approve": approve, "flavors": flavors}[os.Args[1]]; ok {
			os.Exit(cmd(os.Args[2:]))
		}
	}
	topUsage(os.Stderr)
	os.Exit(2)
}

// shell boots a VM and runs an interactive shell in it: the bare initrd's
// root shell, or with -image, the image's own command (zsh) as its user.
func shell(args []string) int {
	fs := flag.NewFlagSet("shell", flag.ExitOnError)
	setUsage(fs)
	o, env, ok := commonFlags(fs)
	if !ok {
		return 1
	}
	image := fs.String("image", "", "boot this built image (from isolagent build) instead of the bare initrd")
	_ = fs.Parse(args)
	o.image, o.dirArgs = *image, fs.Args()
	return sandbox(o, env)
}

// run starts a flavor's agent (Claude Code) in a sandbox for a project:
// isolagent run [-flavor name] [dir]
func run(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	setUsage(fs)
	o, env, ok := commonFlags(fs)
	if !ok {
		return 1
	}
	flavorName := fs.String("flavor", "claude-sandbox", "the sandbox flavor")
	image := fs.String("image", "", "image to boot (default <data>/images/<flavor>.ext4)")
	cont := fs.Bool("c", false, "continue the newest agent session")
	session := fs.String("s", "", "resume the agent session with this id")
	shellOnly := fs.Bool("shell", false, "start zsh instead of the agent")
	startFlags(fs, &o)
	_ = fs.Parse(args)
	f, err := pickFlavor(fs, &o, env, *flavorName, *image, true)
	if err != nil {
		log.Print(err)
		return 1
	}
	cmd, err := agentCmd(f, *cont, *session, *shellOnly)
	if err != nil {
		log.Print(err)
		return 2
	}
	o.cmd = cmd
	return sandbox(o, env)
}

// startFlags registers what run and up share about a start: its name, its
// published ports, and the folders it shares besides the project.
func startFlags(fs *flag.FlagSet, o *sandboxOpts) {
	fs.Var((*portSpecs)(&o.publish), "p", "publish `host:guest` on the host's 127.0.0.1 (or one port for both; or a range, 41000-41009); repeatable")
	fs.StringVar(&o.name, "name", "", "the sandbox's `name`, instead of <flavor>-<folder name>: lowercase letters, digits, dashes")
	fs.BoolVar(&o.samePath, "same-path", false, "mount the project at its host path in the sandbox instead of /work")
	fs.Var((*dirList)(&o.share), "share", "share this host `dir` read-write, at the same path; repeatable")
	fs.Var((*dirList)(&o.readOnly), "read-only", "share this host `dir` read-only, at the same path; repeatable")
	fs.Var((*dirList)(&o.gitDir), "git-dir", "share this repository's `.git` read-write, at the same path, for worktrees of it in a shared folder; repeatable")
}

// dirList collects a repeated flag naming host folders, as absolute paths:
// the supervisor may run from another directory than the command.
type dirList []string

func (d *dirList) String() string { return strings.Join(*d, ",") }
func (d *dirList) Set(s string) error {
	if s == "" {
		return errors.New("want a directory")
	}
	if s != "~" && !strings.HasPrefix(s, "~/") {
		abs, err := filepath.Abs(s)
		if err != nil {
			return err
		}
		s = abs
	}
	*d = append(*d, s)
	return nil
}

// pickFlavor fills in what a managed start (run, up) boots: the named
// flavor's image, or, when neither --flavor nor --image is given and
// projectFile says to look, the project's own flavor and its image.
// With --image and no --flavor, a known agent prefix on the image file
// name picks that flavor; otherwise the default flavor is kept.
func pickFlavor(fs *flag.FlagSet, o *sandboxOpts, env hostEnv, flavorName, image string, projectFile bool) (flavor.Flavor, error) {
	var namedFlavor, namedImage bool
	fs.Visit(func(fl *flag.Flag) {
		namedFlavor = namedFlavor || fl.Name == "flavor"
		namedImage = namedImage || fl.Name == "image"
		o.cpusSet = o.cpusSet || fl.Name == "cpus"
		o.memSet = o.memSet || fl.Name == "mem"
	})
	f, err := flavor.Get(flavorName, env.cfg)
	if err != nil {
		return f, err
	}
	if image != "" && !namedFlavor {
		if imgFlavor, err := flavor.ForImage(image, env.cfg); err == nil {
			f = imgFlavor
		}
	}
	explicit := namedFlavor || namedImage
	if !explicit && projectFile {
		pf, img, err := projectFlavor(fs.Args(), env.home, env.cfg)
		if err != nil {
			return f, err
		}
		if pf != nil {
			f, o.projectFlavor, image = *pf, pf, img
		}
	}
	// With no --flavor and the default never built, the one flavor that is built
	// is the one meant (a Cursor user has only cursor-sandbox).
	if !explicit && o.projectFlavor == nil {
		if name := onlyBuiltFlavor(imagesDir(), f.Name); name != "" {
			if f, err = flavor.Get(name, env.cfg); err != nil {
				return f, err
			}
			log.Printf("using flavor %s, the only one built (pick another with --flavor)", name)
		}
	}
	o.image, o.dirArgs, o.managed = image, fs.Args(), true
	if o.image == "" {
		o.image = filepath.Join(imagesDir(), f.Name+".ext4")
	}
	return f, nil
}

// sandboxOpts is what shell and run start.
type sandboxOpts struct {
	kernel, initrd string
	cpus           *uint
	memMiB         *uint64
	cpusSet        bool // --cpus, --mem were given: they win over the flavor's settings
	memSet         bool
	image          string   // empty: the bare initrd, nothing shared
	dirArgs        []string // the project dir, if given
	cmd            []string // replaces the image's CMD (run: the agent); nil keeps it
	// managed instances (run) have a name, a lock and a control socket, so a
	// second run or exec for the same dir joins the running one.
	managed bool
	publish []string // -p values (run)
	// projectFlavor is the project's own flavor (run, from its .isolagent.toml),
	// used only once the file and the flavor are approved.
	projectFlavor *flavor.Flavor
	// What the caller chose for this start (run, up): a name instead of
	// <flavor>-<folder>, the project at its host path instead of /work, and
	// more folders to share, each at its host path.
	name                    string
	samePath                bool
	share, readOnly, gitDir []string
	// up: this process is the supervisor isolagent up started. It asks
	// nothing, opens no session of its own, and keeps the sandbox until down.
	up *upMode
}

// hostEnv is what every command reads from the Mac.
type hostEnv struct {
	home, configDir string
	cfg             *config.Config
}

// commonFlags reads the config and registers the flags shell and run share.
func commonFlags(fs *flag.FlagSet) (sandboxOpts, hostEnv, bool) {
	env, err := readHostEnv()
	if err != nil {
		log.Print(err)
		return sandboxOpts{}, env, false
	}
	// shortcut: the kernel and initrd are found next to the binary (<repo>/bin), as make builds it.
	root := repoRoot()
	o := sandboxOpts{
		cpus:   fs.Uint("cpus", env.cfg.CPUs, "vCPUs"),
		memMiB: fs.Uint64("mem", env.cfg.MemoryMiB, "memory in MiB"),
	}
	fs.StringVar(&o.kernel, "kernel", filepath.Join(root, "assets/vmlinux"), "uncompressed kernel image (arm64 on macOS, x86_64 on Linux)")
	fs.StringVar(&o.initrd, "initrd", filepath.Join(root, ".out/initrd.cpio"), "initramfs (only without an image)")
	return o, env, true
}

func loadConfig(home string) (*config.Config, error) { return config.Load(config.Path(home), home) }

// readHostEnv finds the home and data folders and reads the config.
func readHostEnv() (hostEnv, error) {
	var env hostEnv
	var err error
	if env.home, err = os.UserHomeDir(); err == nil {
		if env.configDir, err = dataRoot(); err == nil {
			env.cfg, err = loadConfig(env.home)
		}
	}
	return env, err
}

// sandbox boots a VM, prepares it and relays one interactive session. For a
// managed instance that's already running, it joins that one instead. For
// isolagent up (o.up) there's no session and no terminal: once sessions can be
// opened it says so to up's process, and keeps the sandbox until it's stopped.
func sandbox(o sandboxOpts, env hostEnv) int {
	// fail is how a start that didn't happen is reported; stderr is where the
	// user (or up's process) reads about it.
	fail := func(err error) int { log.Print(err); return 1 }
	var stderr io.Writer = os.Stderr
	ask := approver{in: os.Stdin, out: os.Stderr, shared: sharedApprovals(env.configDir)}
	fd := int(os.Stdin.Fd())
	if o.up != nil {
		fail, stderr = o.up.fail, o.up.out
		ask.in, ask.out = nil, io.Discard
	} else if !term.IsTerminal(fd) {
		log.Print("isolagent needs a terminal on stdin")
		return 1
	}
	plan, err := planFor(o.image, o.dirArgs, o.projectFlavor, env.home, env.configDir, env.cfg, instance.Options{Name: o.name, SamePath: o.samePath})
	if err != nil {
		return fail(err)
	}
	if o.managed && o.projectFlavor == nil {
		// Reported before anything is started for it, or made for it: an
		// instance dir left by a start that couldn't happen is just clutter.
		if _, err := os.Stat(o.image); errors.Is(err, fs.ErrNotExist) {
			if o.up != nil {
				return fail(&imageNeeded{Image: o.image, Flavor: plan.Flavor.Dir})
			}
			return fail(missingImage(o.image, buildCommand(o, plan)))
		}
	}

	// The flavor's settings file is yours; a project's can be the agent's
	// work, so it's read once here and used only after approval: later edits
	// wait for the next start.
	var flavorSettings, project *config.Settings
	var kits []kitManifest
	if plan != nil && o.projectFlavor == nil { // a project's flavor is read from its approved snapshot, below
		if flavorSettings, err = config.LoadSettings(plan.Flavor.Settings); err != nil {
			return fail(err)
		}
		if err := checkKitKeys(plan.Flavor.Settings, flavorSettings, true); err != nil {
			return fail(err)
		}
		// The kits come from what the image was built with; a flavor edited
		// since only gets a warning, its kits apply after a rebuild.
		if kits, err = readKits(o.image); err != nil {
			return fail(err)
		}
		var listed []string
		if flavorSettings != nil {
			listed = flavorSettings.Kits
		}
		if why := staleKits(kits, listed, config.KitsDir(plan.Flavor.Dir)); why != "" {
			log.Printf("%s: rebuild it to match (isolagent build %s)", why, plan.Flavor.Name)
		}
	}
	var ln net.Listener
	var consoleLog string // the instance dir's for a managed run, else a private temp dir's
	var info instance.Info
	var instDir string
	if o.managed {
		name := plan.Name
		dir := instance.Dir(env.configDir, name)
		instDir = dir
		sock, err := instance.SocketPath(name)
		if err != nil {
			return fail(err)
		}
		var lock *instance.Lock
		for start := time.Now(); ; time.Sleep(200 * time.Millisecond) {
			var ok bool
			if lock, ok, err = instance.TryLock(dir); err != nil {
				return fail(err)
			} else if ok {
				break
			}
			// A name made from the folder's is also another folder's of the
			// same name, whose sandbox has another project as its workdir; a
			// --name can be one already in use for another folder.
			running, _ := instance.ReadInfo(dir) // not written yet when it has just started
			if running.Workdir != "" && running.Workdir != plan.Workdir {
				if o.name == "" {
					return fail(fmt.Errorf("%s is already running, for %s: this folder has the same name, and would get that one's files. Give this sandbox its own name: --name <name>", name, running.Workdir))
				}
				return fail(fmt.Errorf("%s is already running, for %s, not %s: stop it first (isolagent down %s), or use another --name", name, running.Workdir, plan.Workdir, name))
			}
			if o.up == nil {
				if err := openDiag(dir, false); err != nil {
					log.Printf("supervisor log: %v", err) // the sandbox works without it
				}
				// Like docker exec into the running container: no entrypoint this time.
				log.Printf("%s is already running: joining it", name)
				if o.samePath || len(o.share)+len(o.readOnly)+len(o.gitDir) > 0 || o.cpusSet || o.memSet {
					log.Print("what a sandbox shares, and its size, are decided when it starts: --same-path, --share, --read-only, --git-dir, --cpus and --mem are ignored")
				}
				if len(o.publish) > 0 {
					if _, err := requestPorts(sock, o.publish); err != nil {
						log.Printf("ports: %v", err)
					}
				}
				code, err := runShell(joinDial(sock), fd, proto.SessionHeader{Argv: joinArgv(o.cmd)}, nil)
				return joinReport(dir, code, err)
			}
			// up: running means sessions can be opened. A supervisor that is
			// still starting, or on its way out, is waited for: then it's
			// reported, or the lock is free and this one starts.
			st, serr := requestStatus(sock, 2*time.Second)
			if serr == nil && !st.Stopping || errors.Is(serr, errOldSupervisor) {
				if o.samePath || len(o.share)+len(o.readOnly)+len(o.gitDir) > 0 || o.cpusSet || o.memSet || o.up.idle > 0 || o.up.noProjectFile {
					log.Print("what a sandbox shares, and its size, --idle-timeout and --no-project-file, are decided when it starts: ignored for this one, which is running already")
				}
				if len(o.publish) > 0 {
					if _, err := requestPorts(sock, o.publish); err != nil {
						log.Printf("ports: %v", err)
					}
				}
				return o.up.running(running, name, dir)
			}
			if time.Since(start) > upWait {
				return fail(fmt.Errorf("%s is being started or stopped by another isolagent, and wasn't ready within %v", name, upWait))
			}
		}
		defer lock.Release()
		if err := openDiag(dir, true); err != nil {
			log.Printf("supervisor log: %v", err) // the sandbox works without it
		}
		consoleLog = filepath.Join(dir, "console.log") // kept: it's where a guest crash shows
		if project, err = config.LoadSettings(filepath.Join(plan.Workdir, config.ProjectFile)); err != nil {
			return fail(err)
		}
		if o.up != nil && o.up.noProjectFile {
			project = nil
		}
		if err := errors.Join(noVMSize(filepath.Join(plan.Workdir, config.ProjectFile), project), noOpenURLs(filepath.Join(plan.Workdir, config.ProjectFile), project)); err != nil {
			return fail(err)
		}
		if err := checkKitKeys(filepath.Join(plan.Workdir, config.ProjectFile), project, false); err != nil {
			return fail(err)
		}
		if o.projectFlavor != nil {
			if flavorSettings, err = useProjectFlavor(plan, project, dir, o.image, ask); err != nil {
				return fail(err)
			}
			log.Printf("using %s, with the flavor %s", filepath.Join(plan.Workdir, config.ProjectFile), o.projectFlavor.Dir)
		} else if project != nil {
			use, err := ask.project(project, nil, plan.Workdir, dir)
			if err != nil {
				return fail(err)
			}
			if !use {
				log.Printf("starting without %s", config.ProjectFile)
				project = nil
			} else {
				log.Printf("using %s", filepath.Join(plan.Workdir, config.ProjectFile))
			}
		}
		if err := vmSize(&o, flavorSettings); err != nil {
			return fail(err)
		}
		info = instance.Info{Name: name, Flavor: plan.Flavor.Name, Workdir: plan.Workdir, PID: os.Getpid(), Started: time.Now(),
			GuestWorkdir: plan.GuestWorkdir, StateDir: plan.StateHost(), CPUs: *o.cpus, MemoryMiB: *o.memMiB}
		if err := instance.WriteInfo(dir, info); err != nil {
			return fail(err)
		}
		defer os.Remove(filepath.Join(dir, "instance.json"))
		os.Remove(sock) // left by a crashed supervisor: the lock says nobody's using it
		if ln, err = net.Listen("unix", sock); err != nil {
			return fail(err)
		}
		defer os.Remove(sock)
		defer ln.Close()
	}
	if plan != nil {
		// From here on, env.cfg keeps only the provider this sandbox uses.
		cfg, choice, from, err := modelAccess(env.cfg, flavorSettings, project)
		if err != nil {
			return fail(err)
		}
		env.cfg, plan.Flavor = cfg, plan.Flavor.WithConfig(cfg)
		if from != "" {
			log.Printf("model access: %s (from %s)", choice, from)
		}
		// The caller's own shares first: a settings file's read_only that
		// overlaps one is the one that's skipped.
		if err := plan.AddShares(o.share, o.readOnly, o.gitDir, env.home); err != nil {
			return fail(err)
		}
		for _, s := range []*config.Settings{flavorSettings, project} {
			if s != nil {
				plan.AddReadOnly(s.ReadOnly, env.home)
			}
		}
		if err := checkWritable(plan, config.Path(env.home), o.projectFlavor == nil); err != nil {
			return fail(err)
		}
		for _, n := range plan.Notes {
			log.Print(n)
		}
		if o.managed { // now that the shares are known
			info.Shares = plan.ShareInfos()
			if err := instance.WriteInfo(instDir, info); err != nil {
				return fail(err)
			}
		}
	}

	// From here to the agent's first screen the user waits: a spinner on
	// stderr says what for. Log lines and setup output go through it. For up
	// each step is a line of its own.
	what := "sandbox"
	if plan != nil {
		what = plan.Name
	}
	pr := startProgress(stderr, o.up == nil && term.IsTerminal(int(os.Stderr.Fd())), what)
	pr.lines = o.up != nil
	setLogOutput(pr)
	finished := false
	finish := func(msg string) {
		if !finished {
			finished = true
			pr.Finish(msg)
			setLogOutput(stderr)
		}
	}
	defer finish("")

	if consoleLog == "" {
		if consoleLog, err = tempLog("console.log"); err != nil {
			return fail(err)
		}
	}
	vmCfg := vm.Config{Kernel: o.kernel, Initrd: o.initrd, CPUs: *o.cpus, MemoryMiB: *o.memMiB, ConsoleLog: consoleLog}
	// In the bare initrd there's no image to take defaults from, so ask for a root shell.
	argv := []string{"/bin/sh", "-l"}
	if o.image != "" {
		pr.Step("cloning the image")
		clone, err := cloneImage(o.image, buildCommand(o, plan))
		if err != nil {
			return fail(err)
		}
		defer os.Remove(clone)
		// Booting from the image's disk; empty argv makes agentd run the
		// image's ENTRYPOINT + CMD (or o.cmd) as its USER.
		vmCfg.Initrd, vmCfg.Disk, argv = "", clone, nil
		vmCfg.Shares = plan.VMShares()
	}
	pr.Step("booting the VM")
	m, err := vm.Start(vmCfg)
	if err != nil {
		return fail(err)
	}
	headless := slices.Contains(m.Hello().Features, proto.FeatureStderr)
	if o.up != nil && !headless {
		log.Print("this image was built before isolagent exec --no-tty existed: until it's rebuilt (isolagent build), only sessions with a terminal work in it")
	}

	// Shares, host files, the egress gate and credentials are in place before
	// the agent starts. runShell restores the terminal before returning, so
	// everything printed from here on appears normally.
	code := 0
	var extraEnv []string
	var gw *gateway
	// Sessions start in the project: the image's WORKDIR is /work, so only a
	// project mounted somewhere else has to be named.
	cwd := ""
	if plan != nil && plan.GuestWorkdir != instance.GuestWork {
		cwd = plan.GuestWorkdir
	}
	if plan != nil {
		if extraEnv, gw, err = prepare(m, plan, env, flavorSettings, project, kits, pr); gw != nil {
			defer gw.stop()
		}
	}
	if setup := append(kitSetup(kits), setupCommands(flavorSettings, project)...); err == nil && len(setup) > 0 {
		run := func(h proto.SessionHeader) (int, error) {
			pr.stepf("running setup: %s", shortCmd(h.Argv[len(h.Argv)-1]))
			h.Cwd = cwd
			return m.Run(h, nil, pr)
		}
		if serr := runSetup(run, setup, extraEnv); serr != nil {
			log.Printf("%v; the agent starts anyway", serr)
		}
	}
	if err == nil && o.up != nil {
		// No first session runs the image's ENTRYPOINT here, and later ones
		// never do: it runs once now, since it's what puts the host's
		// instructions and settings where the agent reads them.
		pr.Step("running the image's entrypoint")
		ecode, eerr := m.Run(proto.SessionHeader{Cmd: []string{"true"}, ExtraEnv: extraEnv, Cwd: cwd}, nil, pr)
		if eerr != nil {
			err = fmt.Errorf("the image's entrypoint: %w", eerr)
		} else if ecode != 0 {
			err = fmt.Errorf("the image's entrypoint exited with %d", ecode)
		}
	}
	clockStop := make(chan struct{})
	defer close(clockStop)
	go m.KeepClock(clockStop, 30*time.Second)
	down := make(chan struct{})
	var ctl *control
	if err == nil && ln != nil {
		var once sync.Once
		pub := newPublisher(func() (net.Conn, error) { return m.Dial(proto.PublishPort) }, gw.proxy.TunnelPorts)
		defer pub.stop()
		for _, spec := range o.publish {
			if err := pub.publish(spec); err != nil {
				log.Printf("ports: %v", err) // the agent still works without it
			}
		}
		ctl = &control{dial: m.DialSession, env: extraEnv, cwd: cwd, features: m.Hello().Features,
			down: func() { once.Do(func() { close(down) }) }, allow: gw.allow, allowed: gw.allowed, pub: pub, query: guestQueries(m.Call)}
		if o.up != nil {
			ctl.idle = o.up.idle
		}
		go ctl.serve(ln)
	}
	switch {
	case err != nil:
	case o.up != nil:
		finish("ready")
		// up's process has what it waited for, and may be gone from here on:
		// nothing more is written to it.
		stderr = io.Discard
		setLogOutput(stderr)
		o.up.ready(info, instDir)
		ctl.watchIdle()
		diag.Printf("stopping: %s", o.up.wait(down, m))
	default:
		finish("ready")
		closed := func() {}
		if ctl != nil {
			closed = ctl.sessionOpened()
		}
		code, err = runShell(m.DialSession, fd, proto.SessionHeader{Argv: argv, Cmd: o.cmd, ExtraEnv: extraEnv, Cwd: cwd}, down)
		closed()
		diag.Printf("first session over (code %d, %v): shutting the VM down", code, err)
	}
	finish("")
	if errors.Is(err, errStoppedByDown) {
		log.Print(err)
		err = nil
	}
	keepLog := err != nil
	if serr := m.Shutdown(); serr != nil {
		log.Printf("shutdown: %v", serr)
		keepLog = true
	}
	if err != nil && o.up == nil {
		log.Print(err)
	}
	if keepLog {
		log.Printf("guest console log: %s", consoleLog)
		if o.managed {
			log.Printf("supervisor log: %s", filepath.Join(filepath.Dir(consoleLog), "supervisor.log"))
		}
		if err != nil {
			if o.up != nil {
				return fail(err) // last: it ends what up's process reads
			}
			return 1
		}
		return code
	}
	if !o.managed {
		_ = os.RemoveAll(filepath.Dir(consoleLog))
	}
	return code
}

// buildCommand is the command that builds the image o boots, for the
// message when it's missing.
func buildCommand(o sandboxOpts, plan *instance.Plan) string {
	switch {
	case plan == nil:
	case o.projectFlavor != nil:
		return "isolagent build --project"
	case o.image == filepath.Join(imagesDir(), plan.Flavor.Name+".ext4"):
		return "isolagent build " + plan.Flavor.Name
	}
	return "isolagent build <flavor>"
}

// joinShell is the shell a session joining a running instance opens: zsh
// when the image has it, else bash, else sh. Not the image's own command,
// whose entrypoint is start-time setup.
var joinShell = []string{"/bin/sh", "-c", "for s in zsh bash; do command -v $s >/dev/null && exec $s; done; exec sh"}

// joinArgv is what a session joining a running instance runs: the agent
// command for run (cmd), else a shell.
func joinArgv(cmd []string) []string {
	if len(cmd) > 0 {
		return cmd
	}
	return joinShell
}

// report prints a session's error and turns it into an exit code.
func report(code int, err error) int {
	if err != nil {
		log.Print(err)
		return 1
	}
	return code
}

// prepare starts the gate, mounts and pushes, and gathers the env the agent
// gets: proxy settings, credentials, and the flavor's own env. The caller
// stops the returned gateway once the session is over. project, if not
// nil, adds egress rules and tunnel ports; the image's kits add rules,
// tunnel ports and env.
func prepare(m *vm.Machine, plan *instance.Plan, env hostEnv, flavorSettings, project *config.Settings, kits []kitManifest, pr *progress) ([]string, *gateway, error) {
	pr.Step("starting the egress gate")
	md, awsConfig, err := credentialEndpoint(env.cfg)
	if err != nil {
		return nil, nil, err
	}
	if flavorSettings != nil && len(flavorSettings.Allow)+len(kitRules(kits)) == 0 {
		log.Printf("%s has no allow rules: all outbound traffic is denied", plan.Flavor.Settings)
	}
	tunnelPorts := append(slices.Clone(env.cfg.TunnelPorts), kitPorts(kits)...)
	for _, s := range []*config.Settings{flavorSettings, project} {
		if s != nil {
			tunnelPorts = append(tunnelPorts, s.TunnelPorts...)
		}
	}
	var openURLs []string
	if flavorSettings != nil {
		openURLs = flavorSettings.OpenURLs
	}
	openURL := slices.Contains(m.Hello().Features, proto.FeatureOpenURL)
	gw, err := startGateway(m, plan, env.configDir, md, tunnelPorts, kitRules(kits), openURLs)
	if err != nil {
		return nil, nil, err
	}
	if project != nil {
		for _, a := range project.Allow {
			r, err := gw.live.Allow(a)
			if err != nil {
				return nil, gw, fmt.Errorf("%s: allow: %w", config.ProjectFile, err)
			}
			gw.proxy.Note(r, "added by "+config.ProjectFile+" until this sandbox stops")
		}
	}
	for _, h := range bedrockRules(env.cfg.Bedrock) {
		r, err := gw.live.Allow(h)
		if err != nil {
			return nil, gw, fmt.Errorf("[bedrock]: allow: %w", err)
		}
		gw.proxy.Note(r, "added by [bedrock] until this sandbox stops")
	}
	pr.Step("mounting the project and the agent's state")
	if err := instance.Setup(m, plan, pr); err != nil {
		return nil, gw, err
	}
	// Only an agentd that has the open-url mode: an older one in the image would start as the agent.
	if openURL {
		if err := instance.PushOpenURL(m, pr); err != nil {
			return nil, gw, err
		}
	}
	if awsConfig != "" {
		if err := instance.PushExecutable(m, creds.AWSHelperPath, strings.NewReader(creds.AWSHelper(proto.CredsAddr)), pr); err != nil {
			return nil, gw, err
		}
		if err := instance.PushContent(m, plan.Flavor.AWSConfig, strings.NewReader(awsConfig), pr); err != nil {
			return nil, gw, err
		}
	}
	// A Mac login that has expired is reported now, not at the agent's first
	// cloud call. The sandbox still starts: the endpoint asks the Mac again
	// on every request, so logging in fixes it without a restart.
	if md != nil {
		if env.cfg.Vertex != nil {
			pr.Step("getting a Google access token (gcloud)")
		}
		if err := md.Check(); err != nil {
			log.Print(err)
		}
		// Google tokens are renewed in the background, since gcloud is too
		// slow for a request to wait on; why 5 s: see creds.Metadata.KeepFresh.
		fresh := make(chan struct{})
		go md.KeepFresh(fresh, 5*time.Second)
		stop := gw.stop
		gw.stop = func() { close(fresh); stop() }
		if md.AWS != nil {
			pr.Step("assuming the AWS role")
			if err := md.AWS.Check(); err != nil {
				log.Print(err)
			}
		}
	}
	if len(tunnelPorts) > 0 {
		var ports []string
		for _, p := range tunnelPorts {
			ports = append(ports, strconv.Itoa(p))
		}
		if _, err := m.Call("tunnels", ports...); err != nil {
			log.Printf("tunnels: %v", err) // the agent still works without them
		}
	}
	pr.Step("collecting credentials")
	src := creds.Sources{Commands: env.cfg.SecretCommands(), Run: creds.RunSecret, Workdir: plan.Workdir}
	c := creds.Collect(creds.Run, os.Getenv, src)
	key, extra := bedrockKey(env.cfg.Bedrock, creds.Run, os.Getenv, src)
	c.Env, c.Notes = append(c.Env, key.Env...), append(c.Notes, key.Notes...)
	own, custom := injectKeys(env.cfg.Inject, creds.Run, os.Getenv, src)
	c.Env, c.Notes, extra = append(c.Env, own.Env...), append(c.Notes, own.Notes...), append(extra, custom...)
	for _, n := range c.Notes {
		log.Print(n)
	}
	// Tokens the gate can add itself never enter the VM: the guest gets
	// placeholders, and the gate swaps them back for the tokens' own hosts.
	var inj *creds.Injector
	c.Env, inj = creds.Placeholders(c.Env, extra...)
	if !inj.Empty() {
		ca, err := egress.LoadOrCreateCA(filepath.Join(env.configDir, "isolagent", "ca"), inj.Domains())
		if err != nil {
			return nil, gw, err
		}
		pr.Step("trusting the credential CA")
		if err := instance.TrustCA(m, ca.PEM, pr); err != nil {
			return nil, gw, err
		}
		gw.proxy.CA, gw.proxy.Inject = ca, inj // before the agent starts: no traffic yet
	}
	// Kits' env first: the guest keeps the last of a name, so isolagent's own and the flavor's win.
	agentEnvs := append(kitEnv(kits), agentEnv(env.cfg, plan.Flavor, c, !inj.Empty())...)
	if openURL {
		agentEnvs = append(agentEnvs, "BROWSER="+proto.OpenURLCommand)
	}
	agentEnvs = append(agentEnvs, timezoneEnv()...)
	agentEnvs = append(agentEnvs, plan.Env...) // this sandbox's own database, if the agent has one
	// Rootless Docker, in images that have it; the agent works without it.
	pr.Step("starting Docker")
	if resp, err := m.Call("docker"); err != nil {
		log.Printf("docker: %v", err)
	} else if resp.Output != "" {
		agentEnvs = append(agentEnvs, strings.Split(resp.Output, "\n")...)
	}
	return agentEnvs, gw, nil
}

// setupCommands are the setup commands to run before the agent: the
// flavor's, then the project's.
func setupCommands(settings ...*config.Settings) []string {
	var cmds []string
	for _, s := range settings {
		if s != nil {
			cmds = append(cmds, s.Setup...)
		}
	}
	return cmds
}

// timezoneEnv gives the sandbox the Mac's time zone, so times show as on the
// Mac rather than in UTC: TZ from the Mac's env, else from /etc/localtime.
func timezoneEnv() []string {
	if tz := os.Getenv("TZ"); tz != "" {
		return []string{"TZ=" + tz}
	}
	link, _ := os.Readlink("/etc/localtime")
	if tz := zoneFromLink(link); tz != "" {
		return []string{"TZ=" + tz}
	}
	return nil
}

var zoneName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)

// zoneFromLink reads the zone name from /etc/localtime's target, e.g.
// /var/db/timezone/zoneinfo/Europe/Helsinki is Europe/Helsinki.
func zoneFromLink(link string) string {
	_, name, ok := strings.Cut(link, "zoneinfo/")
	if !ok || !zoneName.MatchString(name) {
		return ""
	}
	return name
}

// credentialEndpoint builds the credential endpoint for what's configured:
// Google tokens with [vertex], AWS credentials with [aws] (plus the guest's
// ~/.aws/config), or nothing when neither is set.
func credentialEndpoint(cfg *config.Config) (*creds.Metadata, string, error) {
	if cfg.Vertex == nil && cfg.AWS == nil {
		return nil, "", nil
	}
	md := &creds.Metadata{}
	if v := cfg.Vertex; v != nil {
		md.ProjectID, md.Token = v.ProjectID, creds.GcloudToken(creds.Run)
	}
	awsConfig := ""
	if a := cfg.AWS; a != nil {
		accounts, err := creds.ParseAccounts(a.Accounts)
		if err != nil {
			return nil, "", err
		}
		md.AWS = &creds.AWS{Accounts: accounts, RoleName: a.RoleName, Profile: a.Profile, Run: creds.Run}
		awsConfig = creds.AWSConfig(accounts, a.Region)
	}
	return md, awsConfig, nil
}

// agentEnv is the env added to the image's for the agent: the proxy, the
// credential endpoint's settings, credentials, and the flavor's own env
// (which holds the Vertex settings, if any). With trustCA, tools that keep
// their own CA list are pointed at one that includes isolagent's CA.
func agentEnv(cfg *config.Config, f flavor.Flavor, c creds.Result, trustCA bool) []string {
	env := proto.ProxyEnv()
	if trustCA {
		env = append(env, "NODE_EXTRA_CA_CERTS="+instance.CAPath, "REQUESTS_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt")
	}
	if cfg.Vertex != nil {
		env = append(env, "GCE_METADATA_HOST="+proto.CredsAddr)
	}
	if cfg.AWS != nil {
		// AWS_SDK_LOAD_CONFIG: older SDKs (JS v2, Go v1) read ~/.aws/config
		// only when asked. AWS_EC2_METADATA_DISABLED: with no NIC, a fall
		// back to the instance metadata address would only hang.
		env = append(env, "AWS_REGION="+cfg.AWS.Region, "AWS_DEFAULT_REGION="+cfg.AWS.Region,
			"AWS_SDK_LOAD_CONFIG=1", "AWS_EC2_METADATA_DISABLED=true")
	}
	env = append(env, c.Env...)
	return append(env, f.Env...)
}

// runShell relays one interactive session between this terminal and a VM:
// dial opens the session's connection (to the VM, or through a running
// instance's supervisor) and h says what to run. Closing stop ends the
// session early, as isolagent down does. The terminal is in raw mode only
// for the duration of the call.
func runShell(dial func() (net.Conn, error), fd int, h proto.SessionHeader, stop <-chan struct{}) (int, error) {
	conn, err := dial()
	if err != nil {
		return 0, fmt.Errorf("open session: %w", err)
	}
	defer conn.Close()

	rows, cols := termSize(fd)
	old, err := term.MakeRaw(fd)
	if err != nil {
		return 0, err
	}
	defer term.Restore(fd, old)

	// SIGWINCH: the window was resized. SIGHUP/SIGTERM/SIGINT: the terminal
	// closed or someone killed us; closing conn makes agentd hang up the shell.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGWINCH, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigs)
	resize := make(chan winsize)
	stopped := make(chan syscall.Signal, 1)
	downed := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				if s == syscall.SIGWINCH {
					r, c := termSize(fd)
					resize <- winsize{r, c}
					continue
				}
				diag.Printf("got %v: hanging up the session", s)
				stopped <- s.(syscall.Signal)
				conn.Close()
				return
			case <-stop:
				diag.Print("isolagent down: hanging up the session")
				close(downed)
				conn.Close()
				return
			}
		}
	}()

	h.TTY, h.Rows, h.Cols = true, rows, cols
	out := &modeTracker{w: os.Stdout}
	diag.Printf("session %q: started", h.Argv)
	code, msg, err := relay(conn, h, os.Stdin, out, resize)
	diag.Printf("session %q: ended, code %d, guest error %q, relay error %v", h.Argv, code, msg, err)
	// Whatever the sandbox's program left switched on in the terminal (it
	// couldn't clean up if the session was cut short): switch it off.
	_ = out.restore()
	select {
	case s := <-stopped:
		io.WriteString(os.Stdout, cutShort)
		return 128 + int(s), nil // the shell convention for "killed by signal s"
	case <-downed:
		io.WriteString(os.Stdout, cutShort)
		return 0, errStoppedByDown
	default:
	}
	if err != nil {
		return 0, err
	}
	if msg != "" {
		return 0, errors.New(msg)
	}
	return code, nil
}

var errStoppedByDown = errors.New("stopped by isolagent down")

// runPipes relays one session without a terminal between this process's
// stdin, stdout and stderr and a running sandbox (exec --no-tty): nothing but
// the command's own stdout is written to stdout. SIGHUP, SIGTERM and SIGINT
// close the connection, which makes agentd hang up the command's process
// group; the result is then 128 + the signal, as a shell reports it.
func runPipes(dial func() (net.Conn, error), h proto.SessionHeader) (int, error) {
	conn, err := dial()
	if err != nil {
		return 0, fmt.Errorf("open session: %w", err)
	}
	defer conn.Close()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigs)
	stopped := make(chan syscall.Signal, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case s := <-sigs:
			diag.Printf("got %v: hanging up the session", s)
			stopped <- s.(syscall.Signal)
			conn.Close()
		case <-done:
		}
	}()

	diag.Printf("session %q: started, without a tty", h.Argv)
	code, msg, err := relayPipes(conn, h, os.Stdin, os.Stdout, os.Stderr)
	diag.Printf("session %q: ended, code %d, guest error %q, relay error %v", h.Argv, code, msg, err)
	select {
	case s := <-stopped:
		return 128 + int(s), nil
	default:
	}
	if err != nil {
		return 0, err
	}
	if msg != "" {
		return 0, errors.New(msg)
	}
	return code, nil
}

// cutShort ends the program's last screen when a session is stopped from
// outside: colours reset, and the message that follows starts on a clean line
// below it (the cursor may be in the middle of the program's screen). The
// terminal is still raw here, so it's \r\n.
const cutShort = "\x1b[0m\r\n\x1b[J"

// repoRoot is the parent of the directory holding this binary, or "." if
// that can't be found.
func repoRoot() string {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "."
	}
	return filepath.Dir(filepath.Dir(exe))
}

// dataRoot is the folder isolagent keeps its files in, under isolagent/
// (<data> in doc/configuration.md): your config dir, or for a config named by
// $ISOLAGENT_CONFIG a folder of its own, so two configs never share images,
// agent state, sandboxes, approvals or the credential CA.
func dataRoot() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if ns := config.Namespace(); ns != "" {
		return filepath.Join(d, "isolagent", "configs", ns), nil
	}
	return d, nil
}

// imagesDir holds the built images: <data>/images, outside the install so
// they survive upgrades. Falls back to the repo's images/ without a config dir.
func imagesDir() string {
	d, err := dataRoot()
	if err != nil {
		return filepath.Join(repoRoot(), "images")
	}
	return filepath.Join(d, "isolagent", "images")
}

// termSize returns the terminal's size, or 24x80 if it can't be read.
func termSize(fd int) (rows, cols uint16) {
	w, h, err := term.GetSize(fd)
	if err != nil || w <= 0 || h <= 0 {
		return 24, 80
	}
	return uint16(h), uint16(w) // #nosec G115 -- terminal sizes are positive and far below 65535
}

// onlyBuiltFlavor is the flavor to use instead of def when def's image isn't
// built and exactly one other flavor's is; else "". A project flavor's image
// (it has a .flavor file next to it) and run clones (.name.run-pid) don't count.
func onlyBuiltFlavor(dir, def string) string {
	if _, err := os.Stat(filepath.Join(dir, def+".ext4")); err == nil {
		return ""
	}
	imgs, _ := filepath.Glob(filepath.Join(dir, "*.ext4"))
	var names []string
	for _, img := range imgs {
		if _, err := os.Stat(img + ".flavor"); err == nil || strings.HasPrefix(filepath.Base(img), ".") {
			continue
		}
		names = append(names, strings.TrimSuffix(filepath.Base(img), ".ext4"))
	}
	if len(names) != 1 {
		return ""
	}
	return names[0]
}
