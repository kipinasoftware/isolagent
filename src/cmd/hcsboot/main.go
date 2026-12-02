//go:build windows

// hcsboot is the spike for issue #12 (native Windows): it boots the guest
// kernel and initrd as a Hyper-V utility VM through the Host Compute Service
// (computecore.dll), copies the guest's serial console to a file and stdout,
// and waits for agentd's Hello on a Hyper-V socket (AF_VSOCK in the guest).
//
//	hcsboot [-kernel assets/vmlinux] [-initrd .out/initrd.cpio] [-wait 30s]
//
// Needs an elevated shell with Hyper-V enabled. Not part of isolagent yet.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

var (
	computecore             = windows.NewLazySystemDLL("computecore.dll")
	procCreateOperation     = computecore.NewProc("HcsCreateOperation")
	procCloseOperation      = computecore.NewProc("HcsCloseOperation")
	procWaitResult          = computecore.NewProc("HcsWaitForOperationResult")
	procCreateComputeSystem = computecore.NewProc("HcsCreateComputeSystem")
	procStartComputeSystem  = computecore.NewProc("HcsStartComputeSystem")
	procTerminateSystem     = computecore.NewProc("HcsTerminateComputeSystem")
	procCloseComputeSystem  = computecore.NewProc("HcsCloseComputeSystem")
	procGetProperties       = computecore.NewProc("HcsGetComputeSystemProperties")
)

// hcsCall runs one HCS function that takes an operation as its argument at
// index opArg, waits for the operation and returns its result document.
func hcsCall(name string, p *windows.LazyProc, args []uintptr, opArg int, timeout time.Duration) (string, error) {
	op, _, _ := procCreateOperation.Call(0, 0)
	if op == 0 {
		return "", fmt.Errorf("%s: HcsCreateOperation failed", name)
	}
	defer procCloseOperation.Call(op)
	args[opArg] = op
	if hr, _, _ := p.Call(args...); hr != 0 {
		return "", fmt.Errorf("%s: %w", name, windows.Errno(hr))
	}
	var doc *uint16
	hr, _, _ := procWaitResult.Call(op, uintptr(timeout.Milliseconds()), uintptr(unsafe.Pointer(&doc)))
	result := ""
	if doc != nil {
		result = windows.UTF16PtrToString(doc)
		windows.LocalFree(windows.Handle(unsafe.Pointer(doc)))
	}
	if hr != 0 {
		return result, fmt.Errorf("%s: %w: %s", name, windows.Errno(hr), result)
	}
	return result, nil
}

func utf16(s string) uintptr { return uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(s))) }

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.SetPrefix("hcsboot: ")
	kernel := flag.String("kernel", "assets/vmlinux", "uncompressed x86_64 kernel (vmlinux)")
	initrd := flag.String("initrd", ".out/initrd.cpio", "initramfs")
	cmdline := flag.String("cmdline", "console=ttyS0 earlyprintk=serial", "kernel command line")
	cpus := flag.Int("cpus", 2, "vCPUs")
	memMiB := flag.Int("mem", 1024, "memory in MiB")
	console := flag.String("console", ".out/console/hcsboot.log", "file for the guest's serial console")
	wait := flag.Duration("wait", 30*time.Second, "how long to wait for agentd's Hello")
	flag.Parse()

	abs := func(p string) string {
		a, err := filepath.Abs(p)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := os.Stat(a); err != nil {
			log.Fatal(err)
		}
		return a
	}
	kernelPath, initrdPath := abs(*kernel), abs(*initrd)

	id, err := guid.NewV4()
	if err != nil {
		log.Fatal(err)
	}
	pipe := `\\.\pipe\isolagent-hcsboot-` + id.String()

	// HCS connects to the serial pipe as a client, so listen before starting.
	pl, err := winio.ListenPipe(pipe, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer pl.Close()
	if err := os.MkdirAll(filepath.Dir(*console), 0o755); err != nil {
		log.Fatal(err)
	}
	logf, err := os.Create(*console)
	if err != nil {
		log.Fatal(err)
	}
	defer logf.Close()
	var consoleDone sync.WaitGroup
	consoleDone.Add(1)
	go func() {
		defer consoleDone.Done()
		c, err := pl.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.Copy(io.MultiWriter(logf, os.Stdout), c)
	}()

	doc := map[string]any{
		"Owner":                             "isolagent-hcsboot",
		"SchemaVersion":                     map[string]int{"Major": 2, "Minor": 1},
		"ShouldTerminateOnLastHandleClosed": true,
		"VirtualMachine": map[string]any{
			"StopOnReset": true,
			"Chipset": map[string]any{
				"LinuxKernelDirect": map[string]any{
					"KernelFilePath": kernelPath,
					"InitRdPath":     initrdPath,
					"KernelCmdLine":  *cmdline,
				},
			},
			"ComputeTopology": map[string]any{
				"Memory":    map[string]any{"SizeInMB": *memMiB, "AllowOvercommit": true},
				"Processor": map[string]any{"Count": *cpus},
			},
			"Devices": map[string]any{
				"ComPorts": map[string]any{"0": map[string]any{"NamedPipe": pipe}},
				"HvSocket": map[string]any{
					"HvSocketConfig": map[string]any{
						// SYSTEM and Administrators may bind and connect.
						"DefaultBindSecurityDescriptor":    "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
						"DefaultConnectSecurityDescriptor": "D:P(A;;FA;;;SY)(A;;FA;;;BA)",
					},
				},
			},
		},
	}
	js, _ := json.Marshal(doc)

	if err := procCreateComputeSystem.Find(); err != nil {
		log.Fatalf("computecore.dll: %v (is Hyper-V enabled?)", err)
	}
	t0 := time.Now()
	var sys uintptr
	if _, err := hcsCall("HcsCreateComputeSystem", procCreateComputeSystem,
		[]uintptr{utf16(id.String()), utf16(string(js)), 0, 0, uintptr(unsafe.Pointer(&sys))}, 2, time.Minute); err != nil {
		log.Fatal(err)
	}
	defer procCloseComputeSystem.Call(sys)
	tCreate := time.Since(t0)

	props, err := hcsCall("HcsGetComputeSystemProperties", procGetProperties,
		[]uintptr{sys, 0, utf16(`{"PropertyTypes":[]}`)}, 1, 10*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("created %s in %v: %s", id, tCreate, props)
	var p struct{ RuntimeId string }
	if err := json.Unmarshal([]byte(props), &p); err != nil {
		log.Fatalf("properties: %v", err)
	}
	vmID, err := guid.FromString(p.RuntimeId)
	if err != nil {
		log.Fatalf("RuntimeId %q: %v", p.RuntimeId, err)
	}

	// agentd dials the host's CID 2 on proto.HostPort; over hv_sock that is
	// the service GUID <port>-facb-11e6-bd58-64006a7986d3, from this VM.
	// Listen before starting: the guest dials as soon as agentd runs.
	hl, err := winio.ListenHvsock(&winio.HvsockAddr{VMID: vmID, ServiceID: winio.VsockServiceID(proto.HostPort)})
	if err != nil {
		log.Fatalf("listen hvsock: %v", err)
	}
	defer hl.Close()

	t1 := time.Now()
	if _, err := hcsCall("HcsStartComputeSystem", procStartComputeSystem,
		[]uintptr{sys, 0, 0}, 1, time.Minute); err != nil {
		log.Fatal(err)
	}
	log.Printf("started in %v; waiting %v for agentd", time.Since(t1), *wait)

	type accepted struct {
		hello string
		err   error
	}
	ch := make(chan accepted, 1)
	go func() {
		c, err := hl.Accept()
		if err != nil {
			ch <- accepted{err: err}
			return
		}
		line, err := bufio.NewReader(c).ReadString('\n')
		ch <- accepted{hello: line, err: err}
	}()
	exit := 0
	select {
	case a := <-ch:
		if a.err != nil {
			log.Printf("agentd: %v", a.err)
			exit = 1
		} else {
			log.Printf("agentd Hello %v after start: %s", time.Since(t1), a.hello)
		}
	case <-time.After(*wait):
		log.Printf("no agentd connection within %v", *wait)
		exit = 1
	}

	if _, err := hcsCall("HcsTerminateComputeSystem", procTerminateSystem,
		[]uintptr{sys, 0, 0}, 1, 30*time.Second); err != nil {
		log.Printf("terminate: %v", err)
	}
	pl.Close()
	log.Printf("console log: %s", *console)
	os.Exit(exit)
}
