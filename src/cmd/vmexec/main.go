// vmexec boots a VM, runs one command in it as root through agentd's exec
// op, prints the command's output and exits with its exit code. `make
// test-guest` uses it to run agentd's tests inside the guest.
//
//	vmexec [flags] command [args...]
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/vm"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("vmexec: ")
	kernel := flag.String("kernel", "assets/vmlinux", "uncompressed kernel image (arm64 on macOS, x86_64 on Linux)")
	initrd := flag.String("initrd", ".out/initrd.cpio", "initramfs")
	cpus := flag.Uint("cpus", 2, "vCPUs")
	memMiB := flag.Uint64("mem", 1024, "memory in MiB")
	console := flag.String("console", ".out/console/vmexec.log", "file for the guest's serial console")
	disk := flag.String("disk", "", "raw disk image, seen by the guest as /dev/vda (/dev/sda on Windows)")
	nat := flag.Bool("nat", false, "give the guest a NAT network card (macOS only)")
	var shares []vm.Share
	flag.Func("share", "share a host folder as `tag=path` (mount -t virtiofs tag dir in the guest); repeatable", func(v string) error {
		tag, path, ok := strings.Cut(v, "=")
		if !ok {
			return fmt.Errorf("want tag=path, got %q", v)
		}
		shares = append(shares, vm.Share{Tag: tag, Path: path})
		return nil
	})
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: vmexec [flags] command [args...]")
		os.Exit(2)
	}

	m, err := vm.Start(vm.Config{Kernel: *kernel, Initrd: *initrd, CPUs: *cpus, MemoryMiB: *memMiB, ConsoleLog: *console, Disk: *disk, NAT: *nat, Shares: shares})
	if err != nil {
		log.Fatal(err)
	}
	resp, err := m.Call("exec", flag.Args()...)
	os.Stdout.WriteString(resp.Output)
	if serr := m.Shutdown(); serr != nil {
		log.Printf("shutdown: %v", serr)
	}
	if err != nil {
		log.Fatal(err)
	}
	os.Exit(resp.Exit)
}
