//go:build darwin

// vmbench boots microVMs with Virtualization.framework and measures the
// basics: time to a ready guest agent, exec round-trip latency, host memory
// per VM, and teardown time. Runs `-rounds` rounds of `-p` VMs booted in
// parallel.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/vm"
)

var (
	kernel  = flag.String("kernel", "assets/vmlinux", "kernel image (the host CPU's architecture; see the Makefile)")
	initrd  = flag.String("initrd", ".out/initrd.cpio", "initramfs")
	cpus    = flag.Uint("cpus", 2, "vCPUs per VM")
	memMiB  = flag.Uint64("mem", 512, "memory per VM in MiB")
	par     = flag.Int("p", 1, "VMs booted in parallel per round")
	rounds  = flag.Int("rounds", 5, "rounds")
	execN   = flag.Int("exec", 100, "exec round-trips per VM (/bin/true)")
	cmdline = flag.String("cmdline", "console=hvc0 quiet", "kernel command line")
	logDir  = flag.String("logs", ".out/console", "directory for per-VM serial console logs")
	verbose = flag.Bool("v", false, "print guest uname and memory once")
)

type result struct {
	create, start, ready, stop time.Duration // ready = Start() call → agent hello
	guestUptime                float64       // guest-side boot time at hello
	execs                      []time.Duration
}

func main() {
	log.SetFlags(0)
	flag.Parse()
	check(os.MkdirAll(*logDir, 0o755))

	var all []result
	var hostRSS []float64
	for r := range *rounds {
		res, rss, err := runRound(r)
		if err != nil {
			log.Fatalf("round %d: %v", r, err)
		}
		all = append(all, res...)
		hostRSS = append(hostRSS, rss)
		fmt.Printf("round %d: %d VMs ready, slowest %v\n", r, len(res), slices.MaxFunc(res, func(a, b result) int { return int(a.ready - b.ready) }).ready.Round(time.Millisecond))
	}
	report(all, hostRSS)
}

// runRound boots *par VMs at once, measures each, samples host memory while
// all are up, then shuts them all down.
func runRound(round int) ([]result, float64, error) {
	vms := make([]*sandbox, *par)
	res := make([]result, *par)
	errs := make([]error, *par)

	var wg sync.WaitGroup
	for i := range *par {
		wg.Go(func() {
			vms[i], errs[i] = boot(fmt.Sprintf("r%d-vm%d", round, i), &res[i])
			if errs[i] == nil {
				errs[i] = vms[i].benchExec(&res[i], round == 0 && i == 0)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, 0, err
	}

	rssMiB := virtualizationRSS() / float64(*par)

	for i := range *par {
		wg.Go(func() { errs[i] = vms[i].shutdown(&res[i]) })
	}
	wg.Wait()
	return res, rssMiB, errors.Join(errs...)
}

type sandbox struct {
	name string
	m    *vm.Machine
}

func boot(name string, r *result) (*sandbox, error) {
	m, err := vm.Start(vm.Config{
		Kernel:     *kernel,
		Initrd:     *initrd,
		Cmdline:    *cmdline,
		CPUs:       *cpus,
		MemoryMiB:  *memMiB,
		ConsoleLog: filepath.Join(*logDir, name+".log"),
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	t := m.Timings()
	r.create, r.start, r.ready = t.Create, t.VMStart, t.Ready
	r.guestUptime = m.Hello().Uptime
	return &sandbox{name: name, m: m}, nil
}

func (s *sandbox) benchExec(r *result, show bool) error {
	if show && *verbose {
		for _, argv := range [][]string{{"uname", "-a"}, {"free", "-m"}, {"cat", "/etc/alpine-release"}} {
			resp, err := s.m.Call("exec", argv...)
			if err != nil {
				return err
			}
			fmt.Printf("guest$ %s\n%s", strings.Join(argv, " "), resp.Output)
		}
	}
	for range *execN {
		t := time.Now()
		resp, err := s.m.Call("exec", "/bin/true")
		if err != nil {
			return err
		}
		if resp.Exit != 0 {
			return fmt.Errorf("%s: /bin/true exited %d", s.name, resp.Exit)
		}
		r.execs = append(r.execs, time.Since(t))
	}
	return nil
}

func (s *sandbox) shutdown(r *result) error {
	t := time.Now()
	if err := s.m.Shutdown(); err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	r.stop = time.Since(t)
	return nil
}

// virtualizationRSS sums the resident memory (MiB) of the per-VM
// com.apple.Virtualization.VirtualMachine XPC processes, where guest RAM lives.
func virtualizationRSS() float64 {
	out, err := exec.Command("ps", "-axo", "rss=,comm=").Output()
	if err != nil {
		return 0
	}
	var kib float64
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.Contains(line, "com.apple.Virtualization.VirtualMachine") {
			n, _ := strconv.ParseFloat(f[0], 64)
			kib += n
		}
	}
	return kib / 1024
}

func report(all []result, hostRSS []float64) {
	pick := func(f func(result) time.Duration) []time.Duration {
		var d []time.Duration
		for _, r := range all {
			d = append(d, f(r))
		}
		return d
	}
	var execs []time.Duration
	var uptimes []time.Duration
	for _, r := range all {
		execs = append(execs, r.execs...)
		uptimes = append(uptimes, time.Duration(r.guestUptime*float64(time.Second)))
	}

	fmt.Printf("\n%d VMs (%d rounds × %d parallel), %d vCPU, %d MiB, kernel %s\n",
		len(all), *rounds, *par, *cpus, *memMiB, filepath.Base(*kernel))
	fmt.Printf("%-28s %9s %9s %9s %9s\n", "metric", "min", "p50", "p95", "max")
	row := func(name string, d []time.Duration) {
		slices.Sort(d)
		if len(d) == 0 {
			return
		}
		q := func(p float64) time.Duration { return d[min(len(d)-1, int(p*float64(len(d))))] }
		fmt.Printf("%-28s %9s %9s %9s %9s\n", name, fmtDur(d[0]), fmtDur(q(0.5)), fmtDur(q(0.95)), fmtDur(d[len(d)-1]))
	}
	row("create config + VM", pick(func(r result) time.Duration { return r.create }))
	row("vm.Start()", pick(func(r result) time.Duration { return r.start }))
	row("start → agent ready", pick(func(r result) time.Duration { return r.ready }))
	row("  guest uptime at ready", uptimes)
	row("exec /bin/true round-trip", execs)
	row("poweroff → stopped", pick(func(r result) time.Duration { return r.stop }))
	slices.Sort(hostRSS)
	fmt.Printf("%-28s %8.0fM %8.0fM %9s %8.0fM\n", "host RSS per VM (MiB)", hostRSS[0], hostRSS[len(hostRSS)/2], "", hostRSS[len(hostRSS)-1])
}

func fmtDur(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%.0fµs", float64(d)/float64(time.Microsecond))
	case d < time.Second:
		return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
	default:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
