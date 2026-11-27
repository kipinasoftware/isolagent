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
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

// superviseCmd is the command up runs itself as, for the supervisor: the
// same arguments, in a process of its own that outlives up.
const superviseCmd = "__supervise"

// upWait is how long up waits for a sandbox of the same name that another
// isolagent is starting or stopping.
const upWait = 5 * time.Minute

// upResult is what up --json prints once sessions can be opened.
type upResult struct {
	Name           string `json:"name"`
	Flavor         string `json:"flavor"`
	Workdir        string `json:"workdir"`
	GuestWorkdir   string `json:"guest_workdir"`  // where the workdir is in the sandbox: /work, or the same path
	PID            int    `json:"pid"`            // the supervisor's
	StateDir       string `json:"state_dir"`      // the flavor's state folder on the host
	InstanceDir    string `json:"instance_dir"`   // the sandbox's own folder on the host: its logs
	CPUs           uint   `json:"cpus,omitempty"` // the VM's size: of the running one, when it was up already; left out when an older isolagent started it
	MemoryMiB      uint64 `json:"memory_mib,omitempty"`
	AlreadyRunning bool   `json:"already_running"`
}

// upFailure is what up --json prints when the sandbox wasn't started. The
// exit code says which kind: exitNeedsApproval with Approval, exitNeedsImage
// with Image, else 1.
type upFailure struct {
	Error    string          `json:"error"`
	Approval *approvalNeeded `json:"approval,omitempty"`
	Image    *imageNeeded    `json:"image,omitempty"`
}

// upReport is the one line the supervisor sends up's process: how it went.
type upReport struct {
	Code    int        `json:"code"`
	Result  *upResult  `json:"result,omitempty"`
	Failure *upFailure `json:"failure,omitempty"`
}

// upMode is the supervisor's side of isolagent up.
type upMode struct {
	noProjectFile bool
	idle          time.Duration
	out           *reportWriter  // progress and log lines, to up's stderr
	result        io.WriteCloser // the upReport, to up
	sigs          chan os.Signal // SIGTERM, SIGINT: stop the sandbox
	once          sync.Once
}

// report sends up's process the outcome, once, and ends what it reads: from
// then on it may be gone, and nothing is written to it.
func (u *upMode) report(r upReport) {
	u.once.Do(func() {
		line, _ := json.Marshal(r)
		_, _ = u.result.Write(append(line, '\n'))
		u.result.Close()
		u.out.Close()
	})
}

// fail reports a start that didn't happen, with what the caller needs to act
// on it, and returns the exit code that says which kind it was.
func (u *upMode) fail(err error) int {
	log.Print(err)
	r := upReport{Code: 1, Failure: &upFailure{Error: err.Error()}}
	if errors.As(err, &r.Failure.Approval) {
		r.Code = exitNeedsApproval
	} else if errors.As(err, &r.Failure.Image) {
		r.Code = exitNeedsImage
	}
	u.report(r)
	return r.Code
}

func (u *upMode) ready(info instance.Info, instDir string) {
	u.report(upReport{Result: resultOf(info, info.Name, instDir, false)})
}

// running reports a sandbox that was up already: this process started nothing.
func (u *upMode) running(info instance.Info, name, instDir string) int {
	log.Printf("%s is already running", name)
	u.report(upReport{Result: resultOf(info, name, instDir, true)})
	return 0
}

func resultOf(info instance.Info, name, instDir string, running bool) *upResult {
	return &upResult{Name: name, Flavor: info.Flavor, Workdir: info.Workdir, GuestWorkdir: info.GuestWorkdir,
		PID: info.PID, StateDir: info.StateDir, InstanceDir: instDir, CPUs: info.CPUs, MemoryMiB: info.MemoryMiB, AlreadyRunning: running}
}

// wait blocks until the sandbox is to stop, and says why: isolagent down or
// the idle timeout (down), a signal, or a VM that no longer answers.
func (u *upMode) wait(down <-chan struct{}, m *vm.Machine) string {
	gone := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		// The control connection breaks when the VM dies; a paused one
		// (the Mac sleeping) just answers late. Two misses, so one lost
		// answer doesn't stop a sandbox.
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for misses := 0; misses < 2; {
			select {
			case <-stop:
				return
			case <-t.C:
				if _, err := m.Call("ping"); err != nil {
					misses++
				} else {
					misses = 0
				}
			}
		}
		close(gone)
	}()
	select {
	case <-down:
		return "isolagent down, or the idle timeout"
	case s := <-u.sigs:
		return fmt.Sprintf("got %v", s)
	case <-gone:
		return "the VM stopped answering"
	}
}

// reportWriter passes the supervisor's progress to up's process until it's
// closed, and drops what comes after. Write errors are ignored: up may have
// been killed, and the start goes on without it.
type reportWriter struct {
	mu sync.Mutex
	f  *os.File
}

func (w *reportWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		_, _ = w.f.Write(p)
	}
	return len(p), nil
}

func (w *reportWriter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		w.f.Close()
		w.f = nil
	}
}

// upOpts reads up's flags, in up and again in the supervisor it starts.
func upOpts(args []string) (o sandboxOpts, env hostEnv, u *upMode, asJSON bool, ok bool) {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	setUsage(fs)
	o, env, ok = commonFlags(fs)
	if !ok {
		return o, env, nil, false, false
	}
	u = &upMode{}
	flavorName := fs.String("flavor", "claude-sandbox", "the sandbox flavor")
	image := fs.String("image", "", "image to boot (default <repo>/images/<flavor>.ext4)")
	fs.DurationVar(&u.idle, "idle-timeout", 0, "stop the sandbox after this long with no open sessions, e.g. 30m (default: never)")
	fs.BoolVar(&u.noProjectFile, "no-project-file", false, "start without the project's .isolagent.toml, approved or not")
	fs.BoolVar(&asJSON, "json", false, "print the result as one JSON object: the sandbox, or why it wasn't started")
	startFlags(fs, &o)
	_ = fs.Parse(args)
	if u.idle < 0 {
		log.Print("--idle-timeout: want a duration like 30m")
		return o, env, nil, false, false
	}
	if _, err := pickFlavor(fs, &o, env, *flavorName, *image, !u.noProjectFile); err != nil {
		log.Print(err)
		return o, env, nil, false, false
	}
	o.up = u
	return o, env, u, asJSON, true
}

// up starts a sandbox without a terminal and returns once sessions can be
// opened in it (isolagent exec). The supervisor is a process of its own, in
// its own session, so the caller may exit or be killed; it runs until
// isolagent down, or --idle-timeout. It never asks: a project file that isn't
// approved, or an image that isn't built, is an exit code of its own.
//
//	isolagent up [--name n] [--flavor f] [--cpus N] [--mem MiB] [-p h:g]... [--idle-timeout d] [--json] [dir]
func up(args []string) int {
	// The flags are checked here, so a mistake is this command's usage error.
	_, _, _, asJSON, ok := upOpts(args)
	if !ok {
		return 1
	}
	rep, err := startSupervisor(args, os.Stderr)
	if err == nil && rep.Failure == nil && rep.Result == nil {
		err = errors.New("the supervisor said nothing about the start")
	}
	if err != nil {
		// Still one object on stdout for --json, as for any other failure.
		rep = upReport{Code: 1, Failure: &upFailure{Error: err.Error()}}
		log.Print(err)
	}
	switch {
	case rep.Failure != nil:
		if asJSON {
			printJSON(rep.Failure)
		}
		return max(rep.Code, 1)
	case asJSON:
		return printJSON(rep.Result)
	case rep.Result.AlreadyRunning:
		fmt.Printf("%s is already running\n", rep.Result.Name)
	default:
		fmt.Printf("%s is ready\n", rep.Result.Name)
	}
	return 0
}

// startSupervisor runs this binary again as the supervisor, detached: its own
// session, no terminal, nothing of the caller's open but two pipes. One
// carries its progress, copied to progress; the other its one-line report,
// which is returned. After the report the supervisor closes both.
func startSupervisor(args []string, progress io.Writer) (upReport, error) {
	var rep upReport
	exe, err := os.Executable()
	if err != nil {
		return rep, err
	}
	logR, logW, err := os.Pipe()
	if err != nil {
		return rep, err
	}
	defer logR.Close()
	resR, resW, err := os.Pipe()
	if err != nil {
		logW.Close()
		return rep, err
	}
	defer resR.Close()
	cmd := exec.Command(exe, append([]string{superviseCmd}, args...)...) // #nosec G204 G702 -- this binary, with the arguments it was given
	cmd.ExtraFiles = []*os.File{logW, resW}                              // fds 3 and 4 there
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	logW.Close()
	resW.Close()
	if err != nil {
		return rep, fmt.Errorf("start the supervisor: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	// Ctrl-C while it starts: the supervisor is told to stop, which it does
	// as soon as the start is over.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)
	type read struct {
		line []byte
		err  error
	}
	result := make(chan read, 1)
	go func() {
		line, err := bufio.NewReader(resR).ReadBytes('\n')
		result <- read{line, err}
	}()
	logged := make(chan struct{})
	go func() { _, _ = io.Copy(progress, logR); close(logged) }()

	var got read
	select {
	case got = <-result:
	case s := <-sigs:
		_ = cmd.Process.Signal(syscall.SIGTERM)
		return rep, fmt.Errorf("got %v: the sandbox is stopped once it has started", s)
	}
	// Its last lines, which it wrote before the report.
	select {
	case <-logged:
	case <-time.After(2 * time.Second):
	}
	if got.err != nil || json.Unmarshal(got.line, &rep) != nil {
		select {
		case err := <-exited:
			return rep, fmt.Errorf("the supervisor stopped before the sandbox was ready: %v", err)
		case <-time.After(2 * time.Second):
			return rep, errors.New("the supervisor closed its report without one")
		}
	}
	return rep, nil
}

// supervise is the supervisor up starts (superviseCmd): the sandbox itself,
// reporting to up over the two pipes it was given.
func supervise(args []string) int {
	// os.NewFile never returns nil for these, so check they're up's pipes.
	if !isPipe(3) || !isPipe(4) {
		log.Printf("%s is isolagent up's own; run isolagent up", superviseCmd)
		return 2
	}
	// Not for the processes this one starts: the VMM would hold up's pipes open.
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	out := &reportWriter{f: os.NewFile(3, "up-progress")}
	result := os.NewFile(4, "up-report")
	setLogOutput(out)
	o, env, u, _, ok := upOpts(args)
	if !ok {
		// Said on the progress pipe already.
		line, _ := json.Marshal(upReport{Code: 1, Failure: &upFailure{Error: "the supervisor couldn't read its config or flags"}})
		_, _ = result.Write(append(line, '\n'))
		return 1
	}
	u.out, u.result = out, result
	// No terminal can hang up on it; isolagent down is how it stops, and a
	// plain kill stops it as cleanly.
	signal.Ignore(syscall.SIGHUP)
	u.sigs = make(chan os.Signal, 1)
	signal.Notify(u.sigs, syscall.SIGTERM, syscall.SIGINT)
	code := sandbox(o, env)
	u.report(upReport{Code: code, Failure: &upFailure{Error: "the start failed"}}) // only if nothing was reported
	return code
}

func isPipe(fd int) bool {
	var st syscall.Stat_t
	return syscall.Fstat(fd, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFIFO
}
