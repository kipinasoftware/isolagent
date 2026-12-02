//go:build windows

// hcsboot is the spike for issue #12 (native Windows): it boots a VM with the
// Windows backend (Hyper-V through the Host Compute Service) and checks the
// host-guest channel both ways: control requests on the connection agentd
// opens, and a session the host opens to agentd, with stdin and output.
//
//	hcsboot [-kernel assets/kernel-hyperv/vmlinux] [-initrd .out/initrd.cpio]
//
// Needs an elevated shell with Hyper-V enabled, and a kernel with Hyper-V
// support (scripts/build-kernel-hyperv.sh).
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.SetPrefix("hcsboot: ")
	kernel := flag.String("kernel", "assets/kernel-hyperv/vmlinux", "uncompressed x86_64 kernel with Hyper-V support")
	initrd := flag.String("initrd", ".out/initrd.cpio", "initramfs")
	cmdline := flag.String("cmdline", "", "kernel command line (default: the backend's)")
	cpus := flag.Uint("cpus", 2, "vCPUs")
	memMiB := flag.Uint64("mem", 1024, "memory in MiB")
	console := flag.String("console", ".out/console/hcsboot.log", "file for the guest's serial console")
	flag.Parse()
	vm.Logf = log.Printf

	// Two host folders: one shared writable, one read-only.
	tmp, err := os.MkdirTemp("", "hcsboot-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	work, ro := filepath.Join(tmp, "work"), filepath.Join(tmp, "ro")
	for _, d := range []string{work, ro} {
		if err := os.Mkdir(d, 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "hello.txt"), []byte("from windows\n"), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	shares := []vm.Share{{Tag: "work", Path: work}, {Tag: "ro", Path: ro, ReadOnly: true}}

	m, err := vm.Start(vm.Config{Kernel: *kernel, Initrd: *initrd, Cmdline: *cmdline, CPUs: *cpus, MemoryMiB: *memMiB, ConsoleLog: *console, Shares: shares})
	if err != nil {
		log.Fatal(err)
	}
	t := m.Timings()
	log.Printf("agentd Hello: %+v; create %v, start %v, ready %v", m.Hello(), t.Create, t.VMStart, t.Ready)
	exit := 0
	if err := exercise(m); err != nil {
		log.Printf("FAIL: %v", err)
		exit = 1
	} else if err := exerciseShares(m, work, ro); err != nil {
		log.Printf("FAIL: %v", err)
		exit = 1
	}
	t0 := time.Now()
	if err := m.Shutdown(); err != nil {
		log.Printf("shutdown: %v", err)
		exit = 1
	} else {
		log.Printf("shut down in %v", time.Since(t0))
	}
	os.Exit(exit)
}

func exercise(m *vm.Machine) error {
	t := time.Now()
	if _, err := m.Call("ping"); err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	log.Printf("ping: ok in %v", time.Since(t))

	resp, err := m.Call("exec", "uname", "-a")
	if err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	log.Printf("exec uname -a: exit %d: %s", resp.Exit, strings.TrimSpace(resp.Output))

	// Host to guest: a session on agentd's listener, echoing stdin back.
	t = time.Now()
	var out strings.Builder
	code, err := m.Run(proto.SessionHeader{Argv: []string{"sh", "-c", "echo session up; tr a-z A-Z"}},
		strings.NewReader("stdin round trip\n"), &out)
	if err != nil {
		return fmt.Errorf("session: %w", err)
	}
	log.Printf("session: exit %d in %v: %q", code, time.Since(t), out.String())
	if want := "session up\nSTDIN ROUND TRIP\n"; out.String() != want || code != 0 {
		return fmt.Errorf("session output %q exit %d, want %q exit 0", out.String(), code, want)
	}
	return nil
}

// exerciseShares mounts the Plan 9 shares and checks reads, writes as root
// and as an unprivileged user, and that the host refuses writes to the
// read-only share even when the guest mounts it writable.
func exerciseShares(m *vm.Machine, work, ro string) error {
	if !slices.Contains(m.Hello().Features, proto.FeaturePlan9) {
		return fmt.Errorf("agentd has no %s feature: rebuild the initrd", proto.FeaturePlan9)
	}
	t := time.Now()
	if _, err := m.Call("mount9p", "work", "/work", "rw"); err != nil {
		return fmt.Errorf("mount9p work: %w", err)
	}
	log.Printf("mount9p work: ok in %v", time.Since(t))
	// rw on purpose: the host's server must refuse the write by itself.
	if _, err := m.Call("mount9p", "ro", "/ro", "rw"); err != nil {
		return fmt.Errorf("mount9p ro: %w", err)
	}

	run := func(user, script string) (string, int, error) {
		var out strings.Builder
		code, err := m.Run(proto.SessionHeader{Argv: []string{"sh", "-c", script}, User: user}, nil, &out)
		return out.String(), code, err
	}
	out, code, err := run("root", `cat /work/hello.txt /ro/hello.txt && echo guest-root > /work/root.txt && mkdir -p /work/sub && ln -s hello.txt /work/link && chmod 640 /work/root.txt && ls -ln /work && mount | grep 9p`)
	log.Printf("root session: exit %d\n%s", code, out)
	if err != nil || code != 0 {
		return fmt.Errorf("root session: exit %d, %v", code, err)
	}
	out, code, err = run("root", `echo x > /ro/x.txt`)
	log.Printf("write to the read-only share: exit %d: %s", code, strings.TrimSpace(out))
	if err != nil || code == 0 {
		return fmt.Errorf("write to the read-only share was not refused (exit %d, %v)", code, err)
	}
	out, code, err = run("65534:65534", `id && echo guest-nobody > /work/nobody.txt && ls -ln /work/nobody.txt`)
	log.Printf("uid 65534 session: exit %d\n%s", code, out)
	if err != nil {
		return err
	}
	// Small-file and streaming throughput, for a first impression only:
	// nested virtualization makes these numbers meaningless.
	// Each step is one session, timed from the host (busybox date has no
	// sub-second clock); the empty session is the overhead to subtract.
	for _, step := range []struct{ name, script string }{
		{"baseline: an empty session", `true`},
		{"500 small files written", `cd /work && for i in $(seq 500); do echo $i > f$i; done`},
		{"500 small files read", `cd /work && cat f* > /dev/null`},
		{"500 small files stat'ed", `ls -lR /work > /dev/null`},
		{"64 MiB written", `dd if=/dev/zero of=/work/big bs=1M count=64 2>/dev/null`},
		{"64 MiB read", `cat /work/big > /dev/null`},
	} {
		t := time.Now()
		if out, code, err := run("root", step.script); err != nil || code != 0 {
			return fmt.Errorf("%s: exit %d, %v: %s", step.name, code, err, out)
		}
		log.Printf("%s: %v", step.name, time.Since(t).Round(time.Millisecond))
	}

	for name, want := range map[string]string{"root.txt": "guest-root\n", "nobody.txt": "guest-nobody\n"} {
		b, err := os.ReadFile(filepath.Join(work, name))
		log.Printf("host reads work/%s: %q, %v", name, b, err)
		if name == "root.txt" && (err != nil || string(b) != want) {
			return fmt.Errorf("host side of work/%s: %q, %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(ro, "x.txt")); err == nil {
		return fmt.Errorf("ro/x.txt exists on the host")
	}
	return nil
}
