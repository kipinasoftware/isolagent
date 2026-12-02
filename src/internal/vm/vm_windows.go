//go:build windows

package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
	"golang.org/x/sys/windows"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

const (
	agentTimeout    = 15 * time.Second
	shutdownTimeout = 10 * time.Second
	dialTimeout     = 10 * time.Second
)

// Timings are the boot phases measured by Start.
type Timings struct {
	Create  time.Duration // creating the compute system and listening for agentd
	VMStart time.Duration // HcsStartComputeSystem
	Ready   time.Duration // start → agentd's Hello received
}

// Machine is a running VM with agentd connected to it: a Hyper-V utility VM
// started through the Host Compute Service, booting the kernel and initrd
// directly. The host talks to the guest over Hyper-V sockets, which the
// guest's hv_sock driver offers as AF_VSOCK.
type Machine struct {
	sys     hcsSystem
	vmID    guid.GUID
	disk    string        // the disk file, which the VM's worker process holds a while after it stops
	console net.Listener  // the named pipe HCS connects the serial port to
	stopped chan struct{} // closed when the serial pipe closes: the VM is gone
	agent   *agent
	timings Timings
	cleanup sync.Once
}

// Start creates and boots a VM, then waits for agentd to connect and send Hello.
func Start(cfg Config) (*Machine, error) {
	t0 := time.Now()
	cmdline, err := kernelCmdline(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.NAT {
		return nil, errors.New("a NAT network card is not supported on Windows yet")
	}
	if err := checkShares(cfg.Shares); err != nil {
		return nil, err
	}
	// HCS opens the files itself, so they need absolute paths.
	var files bootFiles
	for _, f := range []struct {
		dst *string
		src string
	}{{&files.kernel, cfg.Kernel}, {&files.initrd, cfg.Initrd}, {&files.disk, cfg.Disk}} {
		if f.src == "" {
			continue
		}
		if *f.dst, err = filepath.Abs(f.src); err != nil {
			return nil, err
		}
		if _, err := os.Stat(*f.dst); err != nil {
			return nil, err
		}
	}

	id, err := guid.NewV4()
	if err != nil {
		return nil, err
	}
	if files.disk != "" {
		// Hyper-V attaches VHDs only: the raw image gets a VHD footer (see
		// vhd.go), and the VM's worker process needs access to the file.
		if err := makeVHD(files.disk); err != nil {
			return nil, fmt.Errorf("disk: %w", err)
		}
		// A differencing VHDX (a run's clone of an image) also needs its parents.
		chain, err := diskChain(files.disk)
		if err != nil {
			return nil, fmt.Errorf("disk: %w", err)
		}
		for _, p := range chain {
			if err := hcsGrantVMAccess(id.String(), p); err != nil {
				return nil, fmt.Errorf("disk: %w", err)
			}
		}
	}
	m := &Machine{stopped: make(chan struct{}), disk: files.disk}
	fail := func(err error) (*Machine, error) {
		m.close()
		return nil, err
	}

	// HCS connects to the serial port's pipe as a client: listen first.
	pipe := `\\.\pipe\isolagent-console-` + id.String()
	if m.console, err = winio.ListenPipe(pipe, nil); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.ConsoleLog), 0o755); err != nil {
		return fail(err)
	}
	logf, err := os.Create(cfg.ConsoleLog)
	if err != nil {
		return fail(err)
	}
	go m.copyConsole(logf)

	sd, err := hvsocketSD()
	if err != nil {
		return fail(err)
	}
	m.sys, err = hcsCreate(id.String(), computeSystemDoc(cfg, files, cmdline, pipe, sd))
	if err != nil {
		return fail(err)
	}
	rid, err := m.sys.runtimeID()
	if err != nil {
		return fail(err)
	}
	if m.vmID, err = guid.FromString(rid); err != nil {
		return fail(fmt.Errorf("runtime id %q: %w", rid, err))
	}
	// Listen before booting: the guest dials the host as soon as agentd runs.
	ln, err := m.Listen(proto.HostPort)
	if err != nil {
		return fail(err)
	}
	defer ln.Close()
	m.timings.Create = time.Since(t0)

	t1 := time.Now()
	if err := m.sys.start(); err != nil {
		return fail(err)
	}
	m.timings.VMStart = time.Since(t1)

	// If the VM stops (kernel panic, agentd exiting), stop waiting for agentd.
	go func() { <-m.stopped; ln.Close() }()
	if m.agent, err = acceptAgent(ln, agentTimeout); err != nil {
		select {
		case <-m.stopped:
			err = fmt.Errorf("VM stopped before agentd connected (%w)", err)
		default:
		}
		return fail(fmt.Errorf("%w; see %s", err, cfg.ConsoleLog))
	}
	m.timings.Ready = time.Since(t1)
	return m, nil
}

// bootFiles are Config's files as absolute paths; empty when not set.
type bootFiles struct{ kernel, initrd, disk string }

// computeSystemDoc is the HCS schema 2.1 document for a utility VM booting
// the kernel (and initrd) directly, with a serial port on the named pipe,
// Hyper-V sockets open to the security descriptor sd (see hvsocketSD), the
// shares as Plan 9 shares and the disk on the synthetic SCSI controller.
func computeSystemDoc(cfg Config, files bootFiles, cmdline, pipe, sd string) map[string]any {
	boot := map[string]any{"KernelFilePath": files.kernel, "KernelCmdLine": cmdline}
	if files.initrd != "" {
		boot["InitRdPath"] = files.initrd
	}
	devices := map[string]any{
		"ComPorts": map[string]any{"0": map[string]any{"NamedPipe": pipe}},
		"Plan9":    map[string]any{"Shares": plan9Shares(cfg.Shares)},
		"HvSocket": map[string]any{
			"HvSocketConfig": map[string]any{
				"DefaultBindSecurityDescriptor":    sd,
				"DefaultConnectSecurityDescriptor": sd,
			},
		},
	}
	if files.disk != "" {
		devices["Scsi"] = map[string]any{"0": map[string]any{"Attachments": map[string]any{
			"0": map[string]any{"Type": "VirtualDisk", "Path": files.disk},
		}}}
	}
	return map[string]any{
		"Owner":                             "isolagent",
		"SchemaVersion":                     map[string]int{"Major": 2, "Minor": 1},
		"ShouldTerminateOnLastHandleClosed": true,
		"VirtualMachine": map[string]any{
			"StopOnReset": true,
			"Chipset":     map[string]any{"LinuxKernelDirect": boot},
			"ComputeTopology": map[string]any{
				"Memory":    map[string]any{"SizeInMB": cfg.MemoryMiB, "AllowOvercommit": true},
				"Processor": map[string]any{"Count": cfg.CPUs},
			},
			"Devices": devices,
		},
	}
}

// copyConsole writes the guest's serial output to logf until the VM is gone,
// which closes the pipe, then marks the machine stopped.
func (m *Machine) copyConsole(logf *os.File) {
	defer close(m.stopped)
	defer logf.Close()
	c, err := m.console.Accept()
	if err != nil {
		return
	}
	defer c.Close()
	_, _ = io.Copy(logf, c)
	Logf("VM stopped")
}

// close ends the VM if it still runs and releases its handle and pipe.
func (m *Machine) close() {
	m.cleanup.Do(func() {
		if m.sys != 0 {
			select {
			case <-m.stopped:
			default:
				_ = m.sys.terminate()
			}
			m.sys.close()
		}
		if m.console != nil {
			m.console.Close() // ends copyConsole's Accept if HCS never connected
		}
		if m.disk != "" {
			if err := waitReleased(m.disk, releaseTimeout); err != nil {
				Logf("%v", err)
			}
		}
	})
}

// releaseTimeout is how long close waits for Hyper-V to let go of the disk.
const releaseTimeout = 10 * time.Second

// waitReleased waits until nothing else has path open: the VM's worker
// process lets go of its disk a moment after the VM stops, and until then
// the caller couldn't rename the image it built or remove a run's clone.
func waitReleased(path string, timeout time.Duration) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		// No sharing: this fails while any other handle is open.
		h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			windows.CloseHandle(h)
			return nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil // gone, or something waiting won't fix
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s is still in use %v after the VM stopped", path, timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (m *Machine) Hello() proto.Hello { return m.agent.hello }
func (m *Machine) Timings() Timings   { return m.timings }

// Call sends one control request (ping, exec, tunnels, clock) to agentd.
func (m *Machine) Call(op string, argv ...string) (proto.Response, error) {
	return m.agent.Call(op, argv...)
}

// DialSession opens a new connection to agentd's session listener; speak
// proto frames on it (see proto.WriteFrame).
func (m *Machine) DialSession() (net.Conn, error) {
	return m.Dial(proto.SessionPort)
}

// Dial opens a connection to a vsock port agentd listens on, such as
// proto.PublishPort. In the guest's hv_sock, port P is the Hyper-V socket
// service <P>-facb-11e6-bd58-64006a7986d3.
func (m *Machine) Dial(port uint32) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	return winio.Dial(ctx, &winio.HvsockAddr{VMID: m.vmID, ServiceID: winio.VsockServiceID(port)})
}

// Run runs one non-interactive session in the guest; see RunSession.
func (m *Machine) Run(h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error) {
	conn, err := m.DialSession()
	if err != nil {
		return 0, fmt.Errorf("open session: %w", err)
	}
	defer conn.Close()
	return RunSession(conn, h, stdin, out)
}

// Listen accepts connections the guest opens to the host on a vsock port,
// such as proto.GuestPort. The listener is bound to this VM's runtime ID: a
// wildcard one never sees the guest's connections.
func (m *Machine) Listen(port uint32) (net.Listener, error) {
	ln, err := winio.ListenHvsock(&winio.HvsockAddr{VMID: m.vmID, ServiceID: winio.VsockServiceID(port)})
	if err != nil {
		return nil, err
	}
	return closedListener{ln}, nil
}

// closedListener reports Accept on a closed listener as net.ErrClosed, as
// the standard library's listeners do and callers check for; go-winio
// reports its own winio.ErrFileClosed.
type closedListener struct{ net.Listener }

func (l closedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if errors.Is(err, winio.ErrFileClosed) {
		err = fmt.Errorf("%w: %w", net.ErrClosed, err)
	}
	return c, err
}

// Shutdown asks agentd to power the guest off and waits for the VM to stop.
// If that fails or takes too long, the VM is terminated.
func (m *Machine) Shutdown() error {
	defer m.close()
	err := m.agent.callWithin(shutdownTimeout, "poweroff")
	m.agent.conn.Close()
	if err != nil {
		return fmt.Errorf("poweroff: %w", err)
	}
	select {
	case <-m.stopped:
		return nil
	case <-time.After(shutdownTimeout):
		return fmt.Errorf("guest did not power off within %v", shutdownTimeout)
	}
}

// Plan 9 share flags in the HCS schema (hcsshim's values).
const (
	plan9ReadOnly      = 0x1 // the host's server refuses writes
	plan9LinuxMetadata = 0x4 // keep Linux owners and modes, in NTFS extended attributes
)

// plan9Shares are cfg's shares for the VM's Plan 9 device. Hyper-V serves
// them all on proto.Plan9Port, each under its tag; agentd mounts one with
// the "mount9p" op.
func plan9Shares(shares []Share) []map[string]any {
	out := []map[string]any{}
	for _, sh := range shares {
		flags := plan9LinuxMetadata
		if sh.ReadOnly {
			flags |= plan9ReadOnly
		}
		out = append(out, map[string]any{
			"Name": sh.Tag, "AccessName": sh.Tag, "Path": sh.Path,
			"Port": proto.Plan9Port, "Flags": flags,
		})
	}
	return out
}

// hvsocketSD is who on the host may listen on and connect to the VM's
// Hyper-V sockets: SYSTEM, Administrators, and the user running isolagent.
// The user's own SID is what lets isolagent run unelevated, as a member of
// Hyper-V Administrators or as an administrator without elevation, whose
// token has Administrators only for deny; other users' VMs stay closed to
// them.
func hvsocketSD() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("the current user's SID: %w", err)
	}
	return fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;%s)", u.User.Sid), nil
}
