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

	m, err := vm.Start(vm.Config{Kernel: *kernel, Initrd: *initrd, Cmdline: *cmdline, CPUs: *cpus, MemoryMiB: *memMiB, ConsoleLog: *console})
	if err != nil {
		log.Fatal(err)
	}
	t := m.Timings()
	log.Printf("agentd Hello: %+v; create %v, start %v, ready %v", m.Hello(), t.Create, t.VMStart, t.Ready)
	exit := 0
	if err := exercise(m); err != nil {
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
