//go:build darwin

package vm

import (
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/Code-Hex/vz/v3"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

const (
	agentTimeout    = 15 * time.Second
	shutdownTimeout = 10 * time.Second
)

// Timings are the boot phases measured by Start, reported by vmbench.
type Timings struct {
	Create  time.Duration // building the VM configuration and VM object
	VMStart time.Duration // inside vz's vm.Start()
	Ready   time.Duration // vm.Start() called → agentd's Hello received
}

// Machine is a running VM with agentd connected to it.
type Machine struct {
	vm      *vz.VirtualMachine
	states  chan struct{} // a state change since the last receive
	agent   *agent
	timings Timings
}

// Start creates and boots a VM, then waits for agentd to connect and send Hello.
func Start(cfg Config) (*Machine, error) {
	t0 := time.Now()
	v, err := newVM(cfg)
	if err != nil {
		return nil, err
	}
	ln, err := v.SocketDevices()[0].Listen(proto.HostPort)
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	m := &Machine{vm: v}
	m.timings.Create = time.Since(t0)

	t1 := time.Now()
	if err := v.Start(); err != nil {
		return nil, err
	}
	m.timings.VMStart = time.Since(t1)

	if m.agent, err = acceptAgent(ln, agentTimeout); err != nil {
		_ = v.Stop()
		return nil, fmt.Errorf("%w; see %s", err, cfg.ConsoleLog)
	}
	m.timings.Ready = time.Since(t1)
	// vz has one notification channel per VM, so this is its only reader.
	m.states = make(chan struct{}, 1)
	go func() {
		for s := range v.StateChangedNotify() {
			Logf("VM state: %v", s)
			select {
			case m.states <- struct{}{}:
			default:
			}
		}
	}()
	return m, nil
}

func newVM(cfg Config) (*vz.VirtualMachine, error) {
	cmdline, err := kernelCmdline(cfg)
	if err != nil {
		return nil, err
	}
	opts := []vz.LinuxBootLoaderOption{vz.WithCommandLine(cmdline)}
	if cfg.Initrd != "" {
		opts = append(opts, vz.WithInitrd(cfg.Initrd))
	}
	bl, err := vz.NewLinuxBootLoader(cfg.Kernel, opts...)
	if err != nil {
		return nil, err
	}
	vc, err := vz.NewVirtualMachineConfiguration(bl, cfg.CPUs, cfg.MemoryMiB<<20)
	if err != nil {
		return nil, err
	}
	serial, err := vz.NewFileSerialPortAttachment(cfg.ConsoleLog, false)
	if err != nil {
		return nil, err
	}
	console, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(serial)
	if err != nil {
		return nil, err
	}
	vc.SetSerialPortsVirtualMachineConfiguration([]*vz.VirtioConsoleDeviceSerialPortConfiguration{console})
	entropy, err := vz.NewVirtioEntropyDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	vc.SetEntropyDevicesVirtualMachineConfiguration([]*vz.VirtioEntropyDeviceConfiguration{entropy})
	sock, err := vz.NewVirtioSocketDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	vc.SetSocketDevicesVirtualMachineConfiguration([]vz.SocketDeviceConfiguration{sock})
	if cfg.Disk != "" {
		att, err := vz.NewDiskImageStorageDeviceAttachment(cfg.Disk, false)
		if err != nil {
			return nil, fmt.Errorf("disk %s: %w", cfg.Disk, err)
		}
		blk, err := vz.NewVirtioBlockDeviceConfiguration(att)
		if err != nil {
			return nil, err
		}
		vc.SetStorageDevicesVirtualMachineConfiguration([]vz.StorageDeviceConfiguration{blk})
	}
	if err := checkShares(cfg.Shares); err != nil {
		return nil, err
	}
	var shares []vz.DirectorySharingDeviceConfiguration
	for _, sh := range cfg.Shares {
		dir, err := vz.NewSharedDirectory(sh.Path, sh.ReadOnly)
		if err != nil {
			return nil, fmt.Errorf("share %s: %w", sh.Tag, err)
		}
		single, err := vz.NewSingleDirectoryShare(dir)
		if err != nil {
			return nil, err
		}
		dev, err := vz.NewVirtioFileSystemDeviceConfiguration(sh.Tag)
		if err != nil {
			return nil, fmt.Errorf("share %s: %w", sh.Tag, err)
		}
		dev.SetDirectoryShare(single)
		shares = append(shares, dev)
	}
	vc.SetDirectorySharingDevicesVirtualMachineConfiguration(shares)
	if cfg.NAT {
		nat, err := vz.NewNATNetworkDeviceAttachment()
		if err != nil {
			return nil, err
		}
		nic, err := vz.NewVirtioNetworkDeviceConfiguration(nat)
		if err != nil {
			return nil, err
		}
		mac, err := vz.NewRandomLocallyAdministeredMACAddress()
		if err != nil {
			return nil, err
		}
		nic.SetMACAddress(mac)
		vc.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{nic})
	}
	if _, err := vc.Validate(); err != nil {
		return nil, err
	}
	return vz.NewVirtualMachine(vc)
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
	return m.vm.SocketDevices()[0].Connect(proto.SessionPort)
}

// Dial opens a connection to a vsock port agentd listens on, such as
// proto.PublishPort.
func (m *Machine) Dial(port uint32) (net.Conn, error) {
	return m.vm.SocketDevices()[0].Connect(port)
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
// such as proto.GuestPort.
func (m *Machine) Listen(port uint32) (net.Listener, error) {
	ln, err := m.vm.SocketDevices()[0].Listen(port)
	if err != nil {
		return nil, err
	}
	return &vsockListener{VirtioSocketListener: ln}, nil
}

// vsockListener makes vz's listener end like a net one: Accept returns
// net.ErrClosed once it's closed. vz's own returns an error of its own once
// and then nil, nil, which a caller that keeps accepting through other
// errors would take for a connection. It accepts through vz's typed method:
// vz's Accept puts a nil *VirtioSocketConnection in a non-nil net.Conn.
type vsockListener struct {
	*vz.VirtioSocketListener
	closed atomic.Bool
}

func (l *vsockListener) Close() error {
	l.closed.Store(true)
	return l.VirtioSocketListener.Close()
}

func (l *vsockListener) Accept() (net.Conn, error) {
	c, err := l.AcceptVirtioSocketConnection()
	switch {
	case l.closed.Load() || c == nil && err == nil:
		if c != nil {
			c.Close()
		}
		return nil, net.ErrClosed
	case err != nil:
		return nil, err
	}
	return c, nil
}

// Shutdown asks agentd to power the guest off and waits for the VM to stop.
// If that fails or takes too long, the VM is stopped by force.
func (m *Machine) Shutdown() error {
	err := m.agent.callWithin(shutdownTimeout, "poweroff")
	m.agent.conn.Close()
	if err != nil {
		_ = m.vm.Stop()
		return fmt.Errorf("poweroff: %w", err)
	}
	timeout := time.After(shutdownTimeout)
	for m.vm.State() != vz.VirtualMachineStateStopped {
		select {
		case <-m.states:
		case <-timeout:
			_ = m.vm.Stop()
			return fmt.Errorf("guest did not power off within %v", shutdownTimeout)
		}
	}
	return nil
}
