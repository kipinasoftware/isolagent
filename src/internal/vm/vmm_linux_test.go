package vm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vmdir"
)

func TestFinderFind(t *testing.T) {
	onPath := map[string]string{"cloud-hypervisor-static": "/usr/bin/cloud-hypervisor-static", "virtiofsd": "/usr/bin/virtiofsd"}
	tests := []struct {
		name      string
		env       map[string]string
		path      map[string]string
		exec      []string
		call      func(finder) (string, error)
		want, err string
	}{
		{"env wins", map[string]string{envCloudHypervisor: "/opt/ch"}, onPath, nil, finder.cloudHypervisor, "/opt/ch", ""},
		{"first name on PATH wins", nil, map[string]string{"cloud-hypervisor": "/a", "cloud-hypervisor-static": "/b"}, nil, finder.cloudHypervisor, "/a", ""},
		{"second name (Arch's -static)", nil, onPath, nil, finder.cloudHypervisor, "/usr/bin/cloud-hypervisor-static", ""},
		{"PATH before fallbacks", nil, onPath, []string{"/usr/lib/virtiofsd"}, finder.virtiofsd, "/usr/bin/virtiofsd", ""},
		{"fallback when not on PATH", nil, nil, []string{"/usr/lib/virtiofsd"}, finder.virtiofsd, "/usr/lib/virtiofsd", ""},
		{"second fallback", nil, nil, []string{"/usr/libexec/virtiofsd"}, finder.virtiofsd, "/usr/libexec/virtiofsd", ""},
		{"virtiofsd in ~/.local/bin before the distribution's", nil, nil, []string{"/home/u/.local/bin/virtiofsd", "/usr/libexec/virtiofsd"}, finder.virtiofsd, "/home/u/.local/bin/virtiofsd", ""},
		{"virtiofsd on PATH before ~/.local/bin", nil, onPath, []string{"/home/u/.local/bin/virtiofsd"}, finder.virtiofsd, "/usr/bin/virtiofsd", ""},
		{"cloud-hypervisor in ~/.local/bin off PATH", nil, nil, []string{"/home/u/.local/bin/cloud-hypervisor"}, finder.cloudHypervisor, "/home/u/.local/bin/cloud-hypervisor", ""},
		{"nothing: says what to do", nil, nil, nil, finder.virtiofsd, "", "install it or set " + envVirtiofsd},
		{"nothing, cloud hypervisor", nil, nil, nil, finder.cloudHypervisor, "", "cloud-hypervisor not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := finder{
				getenv: func(k string) string { return tt.env[k] },
				lookPath: func(n string) (string, error) {
					if p, ok := tt.path[n]; ok {
						return p, nil
					}
					return "", errors.New("not found")
				},
				isExec: func(p string) bool { return slices.Contains(tt.exec, p) },
				home:   "/home/u",
			}
			got, err := tt.call(f)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestVirtiofsdArgs(t *testing.T) {
	tests := []struct {
		name string
		sh   Share
		want []string
	}{
		{"read-write", Share{Tag: "work", Path: "/p"}, []string{"--socket-path=/s", "--shared-dir=/p", "--sandbox=namespace", "--cache=auto"}},
		{"read-only", Share{Tag: "work", Path: "/p", ReadOnly: true}, []string{"--socket-path=/s", "--shared-dir=/p", "--sandbox=namespace", "--cache=auto", "--readonly"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := virtiofsdArgs("/s", tt.sh); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCloudHypervisorArgs(t *testing.T) {
	base := Config{Kernel: "/k", CPUs: 2, MemoryMiB: 1024, ConsoleLog: "/c.log"}
	common := []string{"--kernel", "/k", "--cmdline", "cl", "--cpus", "boot=2", "--memory", "size=1024M",
		"--vsock", "cid=3,socket=/v", "--serial", "file=/c.log", "--console", "off"}
	with := func(c Config, f func(*Config)) Config { f(&c); return c }
	tests := []struct {
		name  string
		cfg   Config
		socks []string
		want  []string
	}{
		{"initrd", with(base, func(c *Config) { c.Initrd = "/i" }), nil, append(slices.Clone(common), "--initramfs", "/i")},
		{"disk only", with(base, func(c *Config) { c.Disk = "/d.ext4" }), nil, append(slices.Clone(common), "--disk", "path=/d.ext4,image_type=raw")},
		{"initrd and disk (the builder)", with(base, func(c *Config) { c.Initrd, c.Disk = "/i", "/d" }), nil,
			append(slices.Clone(common), "--initramfs", "/i", "--disk", "path=/d,image_type=raw")},
		{"shares make memory shareable", with(base, func(c *Config) {
			c.Initrd = "/i"
			c.Shares = []Share{{Tag: "work", Path: "/w"}, {Tag: "state", Path: "/s"}}
		}), []string{"/fs0", "/fs1"}, []string{"--kernel", "/k", "--cmdline", "cl", "--cpus", "boot=2", "--memory", "size=1024M,shared=on",
			"--vsock", "cid=3,socket=/v", "--serial", "file=/c.log", "--console", "off", "--initramfs", "/i",
			"--fs", "tag=work,socket=/fs0", "--fs", "tag=state,socket=/fs1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cloudHypervisorArgs(tt.cfg, "cl", "/v", tt.socks); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestConnectVsock(t *testing.T) {
	tests := []struct {
		name  string
		reply string // what the fake VMM sends back after the request
		err   string
		rest  string // data that must still be readable after the handshake
	}{
		{"ok", "OK 1073741824\n", "", ""},
		{"data right behind the OK is kept", "OK 1\nhello", "", "hello"},
		{"refused", "ERR no such port\n", "ERR no such port", ""},
		{"closed without a reply", "", "EOF", ""},
		{"reply never ends", strings.Repeat("x", 100), "too long", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			got := make(chan string, 1)
			go func() {
				line, _ := bufio.NewReader(b).ReadString('\n')
				got <- line
				io.WriteString(b, tt.reply)
				if tt.rest == "" {
					b.Close()
				}
			}()
			err := connectVsock(a, 1026)
			if line := <-got; line != "CONNECT 1026\n" {
				t.Errorf("sent %q", line)
			}
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.rest != "" {
				buf := make([]byte, len(tt.rest))
				if _, err := io.ReadFull(a, buf); err != nil || string(buf) != tt.rest {
					t.Errorf("after handshake read %q, %v; want %q", buf, err, tt.rest)
				}
			}
		})
	}
}

func TestWaitForSocket(t *testing.T) {
	dir := t.TempDir()
	t.Run("appears", func(t *testing.T) {
		p := filepath.Join(dir, "a")
		go func() { time.Sleep(30 * time.Millisecond); os.WriteFile(p, nil, 0o600) }()
		if err := waitForSocket(p, 2*time.Second, nil); err != nil {
			t.Error(err)
		}
	})
	t.Run("times out", func(t *testing.T) {
		if err := waitForSocket(filepath.Join(dir, "never"), 50*time.Millisecond, nil); err == nil || !strings.Contains(err.Error(), "did not appear") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("process died", func(t *testing.T) {
		dead := make(chan struct{})
		close(dead)
		if err := waitForSocket(filepath.Join(dir, "never2"), 5*time.Second, dead); err == nil || !strings.Contains(err.Error(), "exited") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestTailKeepsTheEnd(t *testing.T) {
	var tl tail
	fmt.Fprint(&tl, strings.Repeat("a", 1000), "the end\n")
	if got := tl.String(); len(got) != tailMax-1 || !strings.HasSuffix(got, "the end") {
		t.Errorf("tail = %d bytes ending %q", len(got), got[len(got)-10:])
	}
}

// The lifecycle tests run Start against fakes: the test binary re-executes
// itself as "cloud-hypervisor" and "virtiofsd" (see TestMain), so no KVM is
// needed. Real boots are checked by hand.

func TestMain(m *testing.M) {
	switch os.Getenv("VM_FAKE") {
	case "ch":
		fakeCloudHypervisor()
	case "virtiofsd":
		fakeVirtiofsd()
	}
	os.Exit(m.Run())
}

// argAfter returns the value following flag in args.
func argAfter(args []string, flag string) string {
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		return ""
	}
	return args[i+1]
}

// fakeVirtiofsdHelp is the part of virtiofsd --help that isolagent looks at.
const fakeVirtiofsdHelp = "Usage: virtiofsd [OPTIONS]\n      --shared-dir <SHARED_DIR>\n      --readonly\n"

func fakeVirtiofsd() {
	if slices.Contains(os.Args[1:], "--help") {
		help := fakeVirtiofsdHelp
		if os.Getenv("VM_FAKE_FSD_OLD") != "" { // 1.10: no --readonly
			help = strings.Replace(help, "      --readonly\n", "", 1)
		}
		fmt.Print(help)
		os.Exit(0)
	}
	if msg := os.Getenv("VM_FAKE_FSD_DIE"); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
	for _, a := range os.Args[1:] {
		if p, ok := strings.CutPrefix(a, "--socket-path="); ok {
			ln, err := net.Listen("unix", p)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			defer ln.Close()
			fmt.Fprintln(os.Stderr, "fake virtiofsd: serving "+p)
			// Until killed. Blocking in Accept, like the real one: a bare select{} in
			// a process with no other goroutines can be aborted by the runtime as a
			// deadlock (it was, on Go 1.26.5).
			for {
				c, err := ln.Accept()
				if err != nil {
					os.Exit(1)
				}
				c.Close()
			}
		}
	}
	os.Exit(2)
}

// fakeCloudHypervisor does what the real one does for isolagent: serves the
// vsock socket (CONNECT <port> → OK, then echo), connects to <sock>_1025 as
// agentd would and sends Hello, answers requests, and exits on poweroff.
func fakeCloudHypervisor() {
	if msg := os.Getenv("VM_FAKE_DIE"); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(3)
	}
	_, sock, _ := strings.Cut(argAfter(os.Args, "--vsock"), "socket=")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil || !strings.HasPrefix(line, "CONNECT ") {
					return
				}
				io.WriteString(c, "OK 1\n")
				io.Copy(c, c)
			}()
		}
	}()
	// Record how we were called, for the test.
	_ = os.WriteFile(sock+".args", []byte(strings.Join(os.Args[1:], "\n")), 0o600)

	conn, err := net.Dial("unix", sock+"_1025")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(conn)
	enc.Encode(proto.Hello{Kernel: "fake"})
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		var req proto.Request
		json.Unmarshal(sc.Bytes(), &req)
		enc.Encode(proto.Response{ID: req.ID})
		if req.Op == "poweroff" {
			os.Exit(0)
		}
	}
	os.Exit(1)
}

// fakeVMM points the finder env vars at scripts that run this test binary as
// the fakes.
func fakeVMM(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for env, mode := range map[string]string{envCloudHypervisor: "ch", envVirtiofsd: "virtiofsd"} {
		script := filepath.Join(dir, mode)
		body := fmt.Sprintf("#!/bin/sh\nVM_FAKE=%s exec %q \"$@\"\n", mode, os.Args[0])
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, script)
	}
}

// leftovers lists isolagent-vm-* directories in the temp dir.
func leftovers(t *testing.T) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(os.TempDir(), "isolagent-vm-*"))
	return m
}

func TestStartLifecycle(t *testing.T) {
	fakeVMM(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	share := filepath.Join(tmp, "work")
	if err := os.Mkdir(share, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: filepath.Join(tmp, "console.log"),
		Shares: []Share{{Tag: "work", Path: share}}}

	m, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Hello().Kernel; got != "fake" {
		t.Errorf("hello kernel = %q", got)
	}
	// prune finds the directory of a dead supervisor by the pid in its name.
	if pid, ok := vmdir.PID(filepath.Base(m.dir)); !ok || pid != os.Getpid() {
		t.Errorf("directory %s: vmdir.PID = %d, %v; want this process's pid", m.dir, pid, ok)
	}
	if tm := m.Timings(); tm.Ready <= 0 || tm.VMStart <= 0 || tm.Create <= 0 {
		t.Errorf("timings = %+v", tm)
	}
	args, _ := os.ReadFile(m.sock + ".args")
	for _, want := range []string{"--fs\ntag=work,socket=" + filepath.Join(m.dir, "fs-0.sock"), "--initramfs\ni", "console=" + consoleDev} {
		if !strings.Contains(string(args), want) {
			t.Errorf("cloud-hypervisor args lack %q:\n%s", want, args)
		}
	}

	// host → guest
	c, err := m.Dial(proto.PublishPort)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "ping\n")
	if line, _ := bufio.NewReader(c).ReadString('\n'); line != "ping\n" {
		t.Errorf("echo = %q", line)
	}
	c.Close()

	// guest → host: the socket the guest's connection would arrive on
	ln, err := m.Listen(proto.GuestPort)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := net.Dial("unix", m.sock+"_1027"); err != nil {
		t.Errorf("dial listener: %v", err)
	} else {
		conn.Close()
	}
	ln.Close()

	if _, err := m.Call("ping"); err != nil {
		t.Errorf("ping: %v", err)
	}
	dir := m.dir
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("socket directory not removed: %v", err)
	}
	for _, p := range m.fsd {
		select {
		case <-p.done:
		default:
			t.Error("virtiofsd still running")
		}
	}
	if left := leftovers(t); len(left) != 0 {
		t.Errorf("leftovers: %v", left)
	}
}

func TestStartFailsFastWhenVMMDies(t *testing.T) {
	fakeVMM(t)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("VM_FAKE_DIE", "bad kernel image")
	start := time.Now()
	_, err := Start(Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: "/x/console.log"})
	if err == nil || !strings.Contains(err.Error(), "bad kernel image") || !strings.Contains(err.Error(), "/x/console.log") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > agentTimeout/2 {
		t.Errorf("took %v: should not wait for the agent timeout", d)
	}
	if left := leftovers(t); len(left) != 0 {
		t.Errorf("leftovers: %v", left)
	}
}

// Start puts the kvm hint in the error when Cloud Hypervisor can't open /dev/kvm.
func TestStartExplainsKVMPermission(t *testing.T) {
	fakeVMM(t)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("VM_FAKE_DIE", "Fatal error: CreateHypervisor(VmCreate(Permission denied (os error 13)))")
	_, err := Start(Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: "/x/console.log"})
	if err == nil || !strings.Contains(err.Error(), "\nhint: ") || !strings.Contains(err.Error(), "kvm group") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartErrors(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Run("NAT", func(t *testing.T) {
		if _, err := Start(Config{Initrd: "i", NAT: true}); err == nil || !strings.Contains(err.Error(), "NAT") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("missing VMM", func(t *testing.T) {
		t.Setenv(envCloudHypervisor, "/nonexistent/ch")
		if _, err := Start(Config{Kernel: "k", Initrd: "i"}); err == nil || !strings.Contains(err.Error(), "/nonexistent/ch") {
			t.Errorf("err = %v", err)
		}
		if left := leftovers(t); len(left) != 0 {
			t.Errorf("leftovers: %v", left)
		}
	})
}

// A virtiofsd that can't start (say, user namespaces are restricted) must be
// reported with its own message, not as a timeout.
func TestStartReportsVirtiofsdFailure(t *testing.T) {
	fakeVMM(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("VM_FAKE_FSD_DIE", "unshare: Operation not permitted")
	share := filepath.Join(tmp, "work")
	if err := os.Mkdir(share, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Start(Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: filepath.Join(tmp, "c.log"),
		Shares: []Share{{Tag: "work", Path: share}}})
	if err == nil || !strings.Contains(err.Error(), "share work") || !strings.Contains(err.Error(), "unshare: Operation not permitted") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > socketTimeout/2 {
		t.Errorf("took %v: should not wait for the socket timeout", d)
	}
	if left := leftovers(t); len(left) != 0 {
		t.Errorf("leftovers: %v", left)
	}
}

func TestVirtiofsdReadOnlyErr(t *testing.T) {
	if err := virtiofsdReadOnlyErr("/v", fakeVirtiofsdHelp, ""); err != nil {
		t.Errorf("1.11+: err = %v", err)
	}
	old := strings.Replace(fakeVirtiofsdHelp, "--readonly", "--thread-pool-size", 1)
	err := virtiofsdReadOnlyErr("/usr/libexec/virtiofsd", old, "/usr/lib/isolagent/scripts/install-virtiofsd.sh")
	if err == nil || !strings.Contains(err.Error(), "virtiofsd 1.11 or later") || !strings.Contains(err.Error(), "/usr/libexec/virtiofsd") ||
		!strings.Contains(err.Error(), "run /usr/lib/isolagent/scripts/install-virtiofsd.sh:") {
		t.Errorf("1.10, script found: err = %v", err)
	}
	err = virtiofsdReadOnlyErr("/usr/libexec/virtiofsd", old, "")
	if err == nil || !strings.Contains(err.Error(), "run isolagent's scripts/install-virtiofsd.sh:") {
		t.Errorf("1.10, no script: err = %v", err)
	}
}

// A read-only share on a virtiofsd without --readonly is refused before
// anything starts, with what to do, instead of virtiofsd's usage error; a
// read-write share on the same virtiofsd still works.
func TestStartReadOnlyShareNeedsNewVirtiofsd(t *testing.T) {
	fakeVMM(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("VM_FAKE_FSD_OLD", "1")
	share := filepath.Join(tmp, "work")
	if err := os.Mkdir(share, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: filepath.Join(tmp, "c.log"),
		Shares: []Share{{Tag: "work", Path: share}, {Tag: "ro0", Path: share, ReadOnly: true}}}
	if _, err := Start(cfg); err == nil || !strings.Contains(err.Error(), "read-only shares need virtiofsd 1.11") {
		t.Fatalf("err = %v", err)
	}
	if left := leftovers(t); len(left) != 0 {
		t.Errorf("leftovers: %v", left)
	}
	cfg.Shares = cfg.Shares[:1]
	m, err := Start(cfg)
	if err != nil {
		t.Fatalf("read-write share: %v", err)
	}
	m.close()
}

// warnings collects what Machines report while they run.
type warnings struct {
	mu   sync.Mutex
	msgs []string
}

func (w *warnings) add(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, fmt.Sprintf(format, args...))
}

func (w *warnings) get() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.msgs)
}

// startWithShare starts a machine on the fake VMM with one share, tag "work".
func startWithShare(t *testing.T) (*Machine, *warnings) {
	t.Helper()
	fakeVMM(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	share := filepath.Join(tmp, "work")
	if err := os.Mkdir(share, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &warnings{}
	old := warnf
	warnf = w.add
	t.Cleanup(func() { warnf = old })
	m, err := Start(Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: filepath.Join(tmp, "c.log"),
		Shares: []Share{{Tag: "work", Path: share}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	return m, w
}

// virtiofsd dying mid-session is reported, naming the share and why.
func TestVirtiofsdDeathIsReported(t *testing.T) {
	m, w := startWithShare(t)
	m.fsd[0].kill()
	deadline := time.Now().Add(5 * time.Second)
	for len(w.get()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := w.get()
	if len(got) != 1 {
		t.Fatalf("warnings = %q, want one", got)
	}
	for _, want := range []string{"share work", "virtiofsd exited", "killed", "fake virtiofsd: serving", "I/O errors"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("warning %q lacks %q", got[0], want)
		}
	}
	// It isn't restarted.
	time.Sleep(2 * vmmExitGrace)
	if n := len(w.get()); n != 1 {
		t.Errorf("%d warnings after the first", n)
	}
	select {
	case <-m.fsd[0].done:
	default:
		t.Error("virtiofsd is running again")
	}
}

func TestNoWarningOnNormalShutdown(t *testing.T) {
	m, w := startWithShare(t)
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * vmmExitGrace)
	if got := w.get(); len(got) != 0 {
		t.Errorf("warnings on a normal shutdown: %q", got)
	}
}

// When the VMM dies, virtiofsd exits with it: one failure, which Start's
// caller learns of from the VMM, not a second report about the share.
func TestNoWarningWhenTheVMMDiesFirst(t *testing.T) {
	m, w := startWithShare(t)
	m.ch.kill()
	<-m.ch.done
	m.fsd[0].kill()
	time.Sleep(2 * vmmExitGrace)
	if got := w.get(); len(got) != 0 {
		t.Errorf("warnings when the VMM died first: %q", got)
	}
}

func TestExitedBriefKeepsTheEnd(t *testing.T) {
	p := &proc{name: "virtiofsd", err: errors.New("exit status 1")}
	p.stderr.Write([]byte(strings.Repeat("x", 300) + "\nlast words\n"))
	got := p.exitedBrief().Error()
	if !strings.HasPrefix(got, "virtiofsd exited (exit status 1): ...x") || !strings.HasSuffix(got, " | last words") || strings.Contains(got, "\n") {
		t.Errorf("got %q", got)
	}
	if len(got) > len("virtiofsd exited (exit status 1): ")+briefMax+20 { // the cut, "...", and newlines becoming " | "
		t.Errorf("%d bytes: too long for one line", len(got))
	}
}

func TestExitedBrief(t *testing.T) {
	tests := []struct {
		name, stderr, want string
	}{
		{"nothing on stderr", "", "virtiofsd exited (exit status 1)"},
		{"one line", "boom\n", "virtiofsd exited (exit status 1): boom"},
		{"lines are joined", "a\n\nb  c\n", "virtiofsd exited (exit status 1): a | | b c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &proc{name: "virtiofsd", err: errors.New("exit status 1")}
			p.stderr.Write([]byte(tt.stderr))
			got := p.exitedBrief().Error()
			if got != tt.want || strings.Contains(got, "\n") {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Real virtiofsd output on Ubuntu 24.04.5 (virtiofsd 1.10.0), as an unprivileged user.
const (
	// the uidmap package isn't installed
	stderrNoNewuidmap = `[2026-10-12T13:16:31Z ERROR virtiofsd::sandbox] sandbox: couldn't setup id mappings: write to uid map failed: failed to execute newuidmap: No such file or directory (os error 2)
`
	// kernel.apparmor_restrict_unprivileged_userns=1, and no profile for this binary's path
	stderrAppArmor = `[2026-10-12T13:16:25Z WARN  virtiofsd::sandbox] Couldn't set the process uid as root: -1
[2026-10-12T13:16:25Z WARN  virtiofsd::sandbox] Couldn't set the process gid as root: -1
[2026-10-12T13:16:25Z ERROR virtiofsd::util] warning: can't apply the parent capabilities: failed to sync capabilities with the kernel
[2026-10-12T13:16:25Z ERROR virtiofsd] Error entering sandbox: CleanMount(Os { code: 13, kind: PermissionDenied, message: "Permission denied" })
`
	// a virtiofsd that is fine: it has started and waits for its client
	stderrStarted = "[2026-10-12T13:16:22Z INFO  virtiofsd] Waiting for vhost-user socket connection...\n"
)

func TestVirtiofsdHint(t *testing.T) {
	tests := []struct {
		name, stderr, want string // want: a substring of the hint, "" for none
	}{
		{"newuidmap missing", stderrNoNewuidmap, "install the uidmap package"},
		{"AppArmor restricts the sandbox", stderrAppArmor, "AppArmor"},
		{"id mappings fail some other way", "ERROR virtiofsd::sandbox] sandbox: couldn't setup id mappings: write to uid map failed: Operation not permitted", "user namespaces may be restricted"},
		{"a different failure: no hint", "ERROR virtiofsd] Error: --shared-dir /nope: No such file or directory\n", ""},
		{"it started: no hint", stderrStarted, ""},
		{"nothing printed", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := virtiofsdHint(tt.stderr)
			switch {
			case tt.want == "" && got != "":
				t.Errorf("hint %q for output that needs none", got)
			case tt.want != "" && !strings.Contains(got, tt.want):
				t.Errorf("hint %q lacks %q", got, tt.want)
			}
		})
	}
	if h := virtiofsdHint(stderrAppArmor); !strings.Contains(h, "Ubuntu and AppArmor") {
		t.Errorf("hint %q doesn't point at the README section", h)
	}
}

func TestCloudHypervisorHint(t *testing.T) {
	const denied = "Fatal error: CreateHypervisor(VmCreate(Permission denied (os error 13)))\nError: Cloud Hypervisor exited with the following chain of errors:\n  0: Failed to open hypervisor interface (is hypervisor interface available?)"
	tests := []struct{ name, stderr, want string }{
		{"no access to /dev/kvm", denied, "kvm group"},
		{"no /dev/kvm", "CreateHypervisor(VmCreate(No such file or directory (os error 2)))", "/dev/kvm doesn't exist"},
		{"a different failure: no hint", "Error: failed to open kernel: Permission denied", ""},
		{"nothing printed", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cloudHypervisorHint(tt.stderr)
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("hint %q, want one containing %q", got, tt.want)
			}
		})
	}
}

// Start puts the hint in the error when virtiofsd fails the way Ubuntu's does.
func TestStartExplainsUbuntuVirtiofsdFailure(t *testing.T) {
	for _, tt := range []struct{ name, stderr, want string }{
		{"AppArmor", stderrAppArmor, "AppArmor"},
		{"newuidmap", stderrNoNewuidmap, "uidmap"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fakeVMM(t)
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			t.Setenv("VM_FAKE_FSD_DIE", strings.TrimSpace(tt.stderr))
			share := filepath.Join(tmp, "work")
			if err := os.Mkdir(share, 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := Start(Config{Kernel: "k", Initrd: "i", CPUs: 1, MemoryMiB: 64, ConsoleLog: filepath.Join(tmp, "c.log"),
				Shares: []Share{{Tag: "work", Path: share}}})
			if err == nil || !strings.Contains(err.Error(), "share work") || !strings.Contains(err.Error(), "\nhint: ") || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
