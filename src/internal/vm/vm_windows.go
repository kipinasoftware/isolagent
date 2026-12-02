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
	switch {
	case cfg.NAT:
		return nil, errors.New("a NAT network card is not supported on Windows yet")
	case cfg.Disk != "":
		return nil, errors.New("a disk image is not supported on Windows yet")
	}
	if err := checkShares(cfg.Shares); err != nil {
		return nil, err
	}
	// HCS opens the kernel and initrd itself, so they need absolute paths.
	kernel, err := filepath.Abs(cfg.Kernel)
	if err != nil {
		return nil, err
	}
	initrd, err := filepath.Abs(cfg.Initrd)
	if err != nil {
		return nil, err
	}
	for _, f := range []string{kernel, initrd} {
		if _, err := os.Stat(f); err != nil {
			return nil, err
		}
	}

	id, err := guid.NewV4()
	if err != nil {
		return nil, err
	}
	m := &Machine{stopped: make(chan struct{})}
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

	m.sys, err = hcsCreate(id.String(), computeSystemDoc(cfg, kernel, initrd, cmdline, pipe))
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

// computeSystemDoc is the HCS schema 2.1 document for a utility VM booting
// the kernel and initrd directly, with a serial port on the named pipe and
// Hyper-V sockets open to SYSTEM and Administrators.
func computeSystemDoc(cfg Config, kernel, initrd, cmdline, pipe string) map[string]any {
	const sd = "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
	return map[string]any{
		"Owner":                             "isolagent",
		"SchemaVersion":                     map[string]int{"Major": 2, "Minor": 1},
		"ShouldTerminateOnLastHandleClosed": true,
		"VirtualMachine": map[string]any{
			"StopOnReset": true,
			"Chipset": map[string]any{
				"LinuxKernelDirect": map[string]any{
					"KernelFilePath": kernel,
					"InitRdPath":     initrd,
					"KernelCmdLine":  cmdline,
				},
			},
			"ComputeTopology": map[string]any{
				"Memory":    map[string]any{"SizeInMB": cfg.MemoryMiB, "AllowOvercommit": true},
				"Processor": map[string]any{"Count": cfg.CPUs},
			},
			"Devices": map[string]any{
				"ComPorts": map[string]any{"0": map[string]any{"NamedPipe": pipe}},
				"Plan9":    map[string]any{"Shares": plan9Shares(cfg.Shares)},
				"HvSocket": map[string]any{
					"HvSocketConfig": map[string]any{
						"DefaultBindSecurityDescriptor":    sd,
						"DefaultConnectSecurityDescriptor": sd,
					},
				},
			},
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
	})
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
	return winio.ListenHvsock(&winio.HvsockAddr{VMID: m.vmID, ServiceID: winio.VsockServiceID(port)})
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
