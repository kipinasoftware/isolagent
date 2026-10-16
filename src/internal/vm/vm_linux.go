package vm

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vmdir"
)

const (
	agentTimeout    = 15 * time.Second
	shutdownTimeout = 10 * time.Second
	socketTimeout   = 5 * time.Second // a VMM helper creating its socket
)

// Timings are the boot phases measured by Start.
type Timings struct {
	Create  time.Duration // starting virtiofsd and listening for agentd
	VMStart time.Duration // starting the Cloud Hypervisor process
	Ready   time.Duration // Cloud Hypervisor started → agentd's Hello received
}

// Machine is a running VM with agentd connected to it. Its VMM is Cloud
// Hypervisor, with one virtiofsd per share; the host talks to the guest over
// Cloud Hypervisor's vsock Unix socket.
type Machine struct {
	dir     string // holds the vsock and virtiofsd sockets
	sock    string // the vsock socket; guest-initiated ports are <sock>_<port>
	ch      *proc
	fsd     []*proc
	tags    []string // the share each virtiofsd serves, parallel to fsd
	agent   *agent
	timings Timings
	cleanup sync.Once

	stopping atomic.Bool // set when we are ending the VM, so exits are expected
	warnf    func(format string, args ...any)
}

// warnf is where Start's machines report trouble while they run (the log, so
// it reaches the terminal). Tests replace it.
var warnf = log.Printf

// Start creates and boots a VM, then waits for agentd to connect and send Hello.
func Start(cfg Config) (*Machine, error) {
	t0 := time.Now()
	cmdline, err := kernelCmdline(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.NAT {
		return nil, errors.New("a NAT network card is not supported on Linux")
	}
	if err := checkShares(cfg.Shares); err != nil {
		return nil, err
	}
	chPath, err := hostFinder.cloudHypervisor()
	if err != nil {
		return nil, err
	}
	var fsdPath string
	if len(cfg.Shares) > 0 {
		if fsdPath, err = hostFinder.virtiofsd(); err != nil {
			return nil, err
		}
	}
	// Unix socket paths are limited to 108 bytes, so the directory is in /tmp
	// rather than next to the console log.
	dir, err := os.MkdirTemp("", vmdir.Prefix(os.Getpid()))
	if err != nil {
		return nil, err
	}
	m := &Machine{dir: dir, sock: filepath.Join(dir, "vsock.sock"), warnf: warnf}
	fail := func(err error) (*Machine, error) {
		m.close()
		return nil, err
	}

	shareSocks := make([]string, len(cfg.Shares))
	for i, sh := range cfg.Shares {
		shareSocks[i] = filepath.Join(dir, fmt.Sprintf("fs-%d.sock", i))
		p, err := startProc("virtiofsd", fsdPath, virtiofsdArgs(shareSocks[i], sh))
		if err != nil {
			return fail(err)
		}
		m.fsd = append(m.fsd, p)
		m.tags = append(m.tags, sh.Tag)
		if err := waitForSocket(shareSocks[i], socketTimeout, p.done); err != nil {
			select {
			case <-p.done:
				err = p.exited()
				if hint := virtiofsdHint(p.stderr.String()); hint != "" {
					err = fmt.Errorf("%w\nhint: %s", err, hint)
				}
			default:
			}
			return fail(fmt.Errorf("share %s: %w", sh.Tag, err))
		}
	}
	// Listen before booting: the guest dials the host as soon as agentd runs.
	ln, err := m.Listen(proto.HostPort)
	if err != nil {
		return fail(err)
	}
	defer ln.Close()
	m.timings.Create = time.Since(t0)

	t1 := time.Now()
	m.ch, err = startProc("cloud-hypervisor", chPath, cloudHypervisorArgs(cfg, cmdline, m.sock, shareSocks))
	if err != nil {
		return fail(err)
	}
	m.timings.VMStart = time.Since(t1)

	// If the VMM dies (bad kernel, bad arguments), stop waiting for agentd.
	go func() { <-m.ch.done; ln.Close() }()
	if m.agent, err = acceptAgent(ln, agentTimeout); err != nil {
		select {
		case <-m.ch.done:
			err = m.ch.exited()
			if hint := cloudHypervisorHint(m.ch.stderr.String()); hint != "" {
				err = fmt.Errorf("%w\nhint: %s", err, hint)
			}
		default:
		}
		return fail(fmt.Errorf("%w; see %s", err, cfg.ConsoleLog))
	}
	m.timings.Ready = time.Since(t1)
	for i, p := range m.fsd {
		go m.watchShare(m.tags[i], p)
	}
	return m, nil
}

// watchShare reports virtiofsd p ending while the VM runs: from then on the
// guest's file operations on the share fail with I/O errors, and nothing else
// would say why. It isn't restarted: the guest's open files wouldn't survive
// it, and a crash is worth seeing. Exits that are expected, because we are
// stopping the VM or the VMM itself died (which makes virtiofsd exit too),
// stay quiet.
func (m *Machine) watchShare(tag string, p *proc) {
	<-p.done
	if m.stopping.Load() {
		return
	}
	select {
	case <-m.ch.done: // the VMM went first
		return
	case <-time.After(vmmExitGrace): // or is about to: its exit and virtiofsd's race
		select {
		case <-m.ch.done:
			return
		default:
		}
	}
	m.warnf("share %s: %v; the sandbox's access to it now fails with I/O errors", tag, p.exitedBrief())
}

// vmmExitGrace is how long watchShare waits to see whether the VMM exited
// too before it reports a virtiofsd exit.
const vmmExitGrace = 200 * time.Millisecond

// close stops the VMM and virtiofsd and removes the socket directory.
func (m *Machine) close() {
	m.cleanup.Do(func() {
		m.stopping.Store(true)
		if m.ch != nil {
			m.ch.kill()
			<-m.ch.done
		}
		for _, p := range m.fsd {
			p.kill()
			<-p.done
		}
		_ = os.RemoveAll(m.dir)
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
// proto.PublishPort.
func (m *Machine) Dial(port uint32) (net.Conn, error) {
	conn, err := net.Dial("unix", m.sock)
	if err != nil {
		return nil, err
	}
	if err := connectVsock(conn, port); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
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
// such as proto.GuestPort. Cloud Hypervisor hands each one to the Unix
// socket <vsock socket>_<port>, which must exist before the guest connects.
func (m *Machine) Listen(port uint32) (net.Listener, error) {
	return net.Listen("unix", m.sock+"_"+strconv.FormatUint(uint64(port), 10))
}

// KeepClock sends the host's time to agentd now and then every interval,
// until stop is closed, so the guest clock is set right again after the host
// slept (which pauses the VM).
func (m *Machine) KeepClock(stop <-chan struct{}, every time.Duration) {
	send := func() { m.Call("clock", strconv.FormatInt(time.Now().UnixNano(), 10)) }
	send()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			send()
		}
	}
}

// Shutdown asks agentd to power the guest off and waits for the VMM to exit.
// If that fails or takes too long, the VM is stopped by force. Either way
// virtiofsd and the socket directory are cleaned up.
func (m *Machine) Shutdown() error {
	m.stopping.Store(true)
	defer m.close()
	_, err := m.agent.Call("poweroff")
	m.agent.conn.Close()
	if err != nil {
		return fmt.Errorf("poweroff: %w", err)
	}
	select {
	case <-m.ch.done:
		return nil
	case <-time.After(shutdownTimeout):
		return fmt.Errorf("guest did not power off within %v", shutdownTimeout)
	}
}
