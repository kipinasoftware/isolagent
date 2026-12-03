package vm

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Environment variables that point at the VMM binaries, for installs that
// aren't on PATH.
const (
	envCloudHypervisor = "ISOLAGENT_CLOUD_HYPERVISOR"
	envVirtiofsd       = "ISOLAGENT_VIRTIOFSD"
)

// finder looks for a program; the funcs are fields so tests can fake them.
type finder struct {
	getenv   func(string) string
	lookPath func(string) (string, error)
	isExec   func(string) bool
	home     string // the user's home, for ~/.local/bin; "" to skip it
}

var hostFinder = finder{
	home:     homeDir(),
	getenv:   os.Getenv,
	lookPath: exec.LookPath,
	isExec: func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
	},
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// find returns the program to run: the path in env if set (used as is, so a
// wrong value fails loudly), else the first of names on PATH, else the first
// executable among fallbacks. Distros differ: Arch ships Cloud Hypervisor as
// cloud-hypervisor-static and virtiofsd under /usr/lib.
func (f finder) find(env string, names, fallbacks []string) (string, error) {
	if p := f.getenv(env); p != "" {
		return p, nil
	}
	for _, n := range names {
		if p, err := f.lookPath(n); err == nil {
			return p, nil
		}
	}
	for _, p := range fallbacks {
		if f.isExec(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s not found: install it or set %s to its path", names[0], env)
}

func (f finder) cloudHypervisor() (string, error) {
	// scripts/install-deps.sh saves it in ~/.local/bin, which a shell that was
	// open before that folder existed doesn't have on its PATH yet.
	var fallbacks []string
	if f.home != "" {
		fallbacks = []string{f.home + "/.local/bin/cloud-hypervisor"}
	}
	return f.find(envCloudHypervisor, []string{"cloud-hypervisor", "cloud-hypervisor-static"}, fallbacks)
}

// virtiofsd in ~/.local/bin is the one scripts/install-virtiofsd.sh downloads
// when the distribution's is too old for read-only shares (Ubuntu 24.04's 1.10),
// so it comes before the distribution's own paths.
func (f finder) virtiofsd() (string, error) {
	fallbacks := []string{"/usr/lib/virtiofsd", "/usr/libexec/virtiofsd"}
	if f.home != "" {
		fallbacks = append([]string{f.home + "/.local/bin/virtiofsd"}, fallbacks...)
	}
	return f.find(envVirtiofsd, []string{"virtiofsd"}, fallbacks)
}

// virtiofsdReadOnlyErr says why the virtiofsd at path, whose --help printed
// help, can't serve a read-only share, or returns nil. --readonly is new in
// virtiofsd 1.11, and 1.10 (Ubuntu 24.04's) stops with a usage error on it.
// The share is refused rather than served without the flag: the guest mounts
// it ro too, but the host's refusal is what holds if the guest is compromised.
// script is the install script to point at, or "" if it wasn't found.
func virtiofsdReadOnlyErr(path, help, script string) error {
	if strings.Contains(help, "--readonly") {
		return nil
	}
	run := "isolagent's scripts/install-virtiofsd.sh"
	if script != "" {
		run = script
	}
	return fmt.Errorf("read-only shares need virtiofsd 1.11 or later, and %s is older (it has no --readonly)\n"+
		"hint: run %s: it installs virtiofsd's static release where isolagent finds it first; "+
		"or set %s to a newer virtiofsd", path, run, envVirtiofsd)
}

// checkVirtiofsdReadOnly runs virtiofsd --help to see if it supports read-only
// shares; see virtiofsdReadOnlyErr.
func checkVirtiofsdReadOnly(path string) error {
	out, err := exec.Command(path, "--help").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s --help: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	return virtiofsdReadOnlyErr(path, string(out), installScript())
}

// installScript is scripts/install-virtiofsd.sh in isolagent's directory, the
// parent of the one holding the (symlink-resolved) binary: the repository, the
// release tarball, or /usr/lib/isolagent for the .deb. "" if it isn't there.
func installScript() string {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return ""
	}
	p := filepath.Join(filepath.Dir(filepath.Dir(exe)), "scripts", "install-virtiofsd.sh")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// virtiofsdArgs shares sh.Path over the vhost-user socket sock. virtiofsd runs
// as the calling user, and it is the host process that handles the guest's
// file requests, so it runs sandboxed: --sandbox=namespace puts it in its own
// user, mount, pid and network namespaces with sh.Path as its root, under a
// seccomp filter, so a bug in it reaches no more than the share. That needs
// unprivileged user namespaces. With one uid mapped, files the guest creates
// belong to the host user. The VMM is the only client.
func virtiofsdArgs(sock string, sh Share) []string {
	args := []string{"--socket-path=" + sock, "--shared-dir=" + sh.Path, "--sandbox=namespace", "--cache=auto"}
	if sh.ReadOnly {
		args = append(args, "--readonly")
	}
	return args
}

// virtiofsdHint says what to do about a virtiofsd that couldn't start its
// namespace sandbox, from what it printed, or "" if it isn't a failure we know.
// Two are common off Arch: the id-mapping helper newuidmap is missing (virtiofsd
// 1.10 on Debian and Ubuntu, where it comes with the uidmap package), and the
// kernel refuses the sandbox's mounts (Ubuntu 24.04+ confines unprivileged user
// namespaces with AppArmor unless the binary has a profile allowing them; its
// own virtiofsd package ships one, but only for /usr/libexec/virtiofsd).
func virtiofsdHint(stderr string) string {
	switch {
	case strings.Contains(stderr, "newuidmap"):
		return "virtiofsd needs newuidmap to set up its sandbox: install the uidmap package (Debian, Ubuntu) or your distribution's equivalent"
	case strings.Contains(stderr, "Error entering sandbox"), strings.Contains(stderr, "couldn't setup id mappings"):
		return "virtiofsd couldn't enter its namespace sandbox: unprivileged user namespaces may be restricted for it (on Ubuntu 24.04 and later, by AppArmor); see \"Ubuntu and AppArmor\" in doc/getting-started.md"
	}
	return ""
}

// cloudHypervisorHint says what to do about a Cloud Hypervisor that couldn't
// open KVM, from what it printed, or "" if it isn't a failure we know. The
// common one is /dev/kvm being root:kvm 0660 (Ubuntu, Debian) with the user not
// in the kvm group; Fedora and Arch grant the logged-in user access instead.
func cloudHypervisorHint(stderr string) string {
	if !strings.Contains(stderr, "CreateHypervisor") && !strings.Contains(stderr, "hypervisor interface") {
		return ""
	}
	switch {
	case strings.Contains(stderr, "Permission denied"):
		return "cloud-hypervisor can't use KVM: your user needs access to /dev/kvm. Add yourself to the kvm group ('sudo usermod -aG kvm $USER'), then log in again"
	case strings.Contains(stderr, "No such file"):
		return "/dev/kvm doesn't exist: enable virtualization (VT-x or AMD-V) in the firmware, or nested virtualization if this is a VM, and load the kvm module"
	}
	return ""
}

// vsockCID is the guest's vsock address. Every VM has its own socket, so it
// needn't differ between VMs.
const vsockCID = 3

// cloudHypervisorArgs is the Cloud Hypervisor command line for cfg.
// vsockSock is the base path of the vsock Unix socket; shareSocks[i] is the
// virtiofsd socket for cfg.Shares[i].
func cloudHypervisorArgs(cfg Config, cmdline, vsockSock string, shareSocks []string) []string {
	mem := "size=" + strconv.FormatUint(cfg.MemoryMiB, 10) + "M"
	if len(cfg.Shares) > 0 {
		mem += ",shared=on" // virtiofsd maps guest memory, so it must be shareable
	}
	args := []string{
		"--kernel", cfg.Kernel,
		"--cmdline", cmdline,
		"--cpus", "boot=" + strconv.FormatUint(uint64(cfg.CPUs), 10),
		"--memory", mem,
		"--vsock", fmt.Sprintf("cid=%d,socket=%s", vsockCID, vsockSock),
		"--serial", "file=" + cfg.ConsoleLog,
		"--console", "off",
	}
	if cfg.Initrd != "" {
		args = append(args, "--initramfs", cfg.Initrd)
	}
	if cfg.Disk != "" {
		// image_type=raw is required: without it Cloud Hypervisor guesses the
		// type and then refuses writes to sector 0, which breaks mkfs.
		args = append(args, "--disk", "path="+cfg.Disk+",image_type=raw")
	}
	for i, sh := range cfg.Shares {
		args = append(args, "--fs", fmt.Sprintf("tag=%s,socket=%s", sh.Tag, shareSocks[i]))
	}
	return args
}

// connectVsock opens a host-to-guest connection on conn, which is connected to
// the VMM's vsock socket: "CONNECT <port>", answered by "OK <host port>".
// It reads byte by byte so nothing after the reply is consumed.
func connectVsock(conn net.Conn, port uint32) error {
	if _, err := fmt.Fprintf(conn, "CONNECT %d\n", port); err != nil {
		return err
	}
	var line []byte
	one := make([]byte, 1)
	for len(line) < 64 {
		if _, err := io.ReadFull(conn, one); err != nil {
			return fmt.Errorf("vsock connect %d: %w", port, err)
		}
		if one[0] == '\n' {
			if len(line) >= 2 && string(line[:2]) == "OK" {
				return nil
			}
			return fmt.Errorf("vsock connect %d: %q", port, line)
		}
		line = append(line, one[0])
	}
	return fmt.Errorf("vsock connect %d: reply too long", port)
}

// waitForSocket waits until path exists. It gives up early if dead is closed
// (the process that should create it exited).
func waitForSocket(path string, timeout time.Duration, dead <-chan struct{}) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		select {
		case <-dead:
			return errors.New("process exited before creating " + path)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not appear within %v", path, timeout)
		}
	}
}

// proc is a child process (the VMM or virtiofsd) that is killed if we die.
type proc struct {
	name   string
	cmd    *exec.Cmd
	done   chan struct{} // closed when the process has exited
	err    error         // its exit status, valid once done is closed
	stderr tail
}

// startProc starts path with args. Pdeathsig makes the kernel kill the child
// when the thread that started it exits, so the thread is pinned to one
// goroutine that also waits for the child: the thread lives exactly as long
// as the child, and a crash or kill of isolagent doesn't leave VMMs behind.
func startProc(name, path string, args []string) (*proc, error) {
	p := &proc{name: name, cmd: exec.Command(path, args...), done: make(chan struct{})}
	p.cmd.Stderr = &p.stderr
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		err := p.cmd.Start()
		started <- err
		if err != nil {
			close(p.done)
			return
		}
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	if err := <-started; err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	return p, nil
}

func (p *proc) kill() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

// exited describes how the process ended, with the end of its stderr.
func (p *proc) exited() error {
	if out := p.stderr.String(); out != "" {
		return fmt.Errorf("%s exited (%v): %s", p.name, p.err, out)
	}
	return fmt.Errorf("%s exited (%v)", p.name, p.err)
}

// exitedBrief is exited on one line, with only the end of stderr: for a
// message printed over a terminal that may be in raw mode, where a multi-line
// message comes out as a staircase.
func (p *proc) exitedBrief() error {
	out := p.stderr.String()
	if len(out) > briefMax {
		out = "..." + out[len(out)-briefMax:]
	}
	out = strings.Join(strings.Fields(strings.ReplaceAll(out, "\n", " | ")), " ")
	if out == "" {
		return fmt.Errorf("%s exited (%v)", p.name, p.err)
	}
	return fmt.Errorf("%s exited (%v): %s", p.name, p.err, out)
}

const briefMax = 160

// tail keeps the last few hundred bytes written to it: enough of a VMM's
// stderr to say why it failed.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailMax = 512

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > tailMax {
		t.buf = t.buf[len(t.buf)-tailMax:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(trimSpace(t.buf))
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}
