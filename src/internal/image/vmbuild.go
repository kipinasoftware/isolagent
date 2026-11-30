package image

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"runtime"
	"syscall"
	"time"

	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

// VMConfig sizes the builder VM and the image disk.
type VMConfig struct {
	Kernel, Initrd string
	CPUs           uint
	MemoryMiB      uint64
	DiskGiB        int64 // the disk file is sparse: it only uses what the image fills
	ConsoleLog     string
}

// BuildImage builds the Dockerfile in opts into an ext4 disk image at out. It
// boots a builder VM with a fresh disk and network, runs Build, and moves the
// disk to out only if the whole build succeeded, so a failed build never
// replaces a good image. The network is a NAT card on the Mac; on Linux there
// is no card (that would need root), and RUN steps reach the network through
// an HTTP proxy over vsock instead, so only proxy-aware tools get out.
func BuildImage(ctx context.Context, out string, vc VMConfig, opts Options) error {
	// Check the Dockerfile first: a mistake in it shouldn't cost a disk and a VM boot.
	if _, _, err := readDockerfile(opts.Dockerfile); err != nil {
		return err
	}
	tmp := out + ".building"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	err = f.Truncate(vc.DiskGiB << 30)
	f.Close()
	defer os.Remove(tmp) // a no-op once it has been renamed
	if err != nil {
		return err
	}

	m, err := vm.Start(vm.Config{Kernel: vc.Kernel, Initrd: vc.Initrd, CPUs: vc.CPUs, MemoryMiB: vc.MemoryMiB,
		ConsoleLog: vc.ConsoleLog, Disk: tmp, NAT: builderUsesNAT(runtime.GOOS)})
	if err != nil {
		return fmt.Errorf("start the builder VM: %w", err)
	}
	if !builderUsesNAT(runtime.GOOS) {
		stop, err := serveBuilderProxy(m, dialNotHost)
		if err != nil {
			m.Shutdown()
			return fmt.Errorf("builder proxy: %w", err)
		}
		defer stop()
		opts.ProxyEnv = proto.ProxyEnv()
	}
	buildErr := Build(ctx, m, opts)
	if err := m.Shutdown(); err != nil && buildErr == nil {
		return fmt.Errorf("stop the builder VM: %w", err)
	}
	if buildErr != nil {
		return buildErr
	}
	return os.Rename(tmp, out)
}

// builderUsesNAT reports whether the builder gets a NAT network card, as on
// the Mac, rather than the proxy.
func builderUsesNAT(goos string) bool { return goos == "darwin" }

// vsockListener is the part of *vm.Machine the proxy needs.
type vsockListener interface {
	Listen(port uint32) (net.Listener, error)
}

// serveBuilderProxy serves the proxy the builder's agentd forwards to
// (proto.HeaderProxy) until stop is called. A build may reach the network as
// it can through NAT on the Mac, so every host is allowed, but not the host's
// own loopback or link-local addresses (a cloud host's metadata service):
// the proxy dials from the host, where NAT gives a build neither. Names are
// resolved here, which is why the builder needs no DNS. Requests aren't
// logged: the build's own output shows what failed. dial is dialNotHost;
// tests reach a local server with a plain dial.
func serveBuilderProxy(m vsockListener, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (stop func(), err error) {
	ln, err := m.Listen(proto.GuestPort)
	if err != nil {
		return nil, err
	}
	p := &egress.Proxy{Policy: allowAll{}, Log: io.Discard, Dial: dial}
	go egress.ServeGuest(ln, map[string]func(net.Conn, string){
		proto.HeaderProxy: func(c net.Conn, _ string) { p.ServeConn(c) },
	}, log.Printf)
	return func() { ln.Close() }, nil
}

type allowAll struct{}

func (allowAll) Check(string, int, bool) egress.Decision {
	return egress.Decision{Allow: true, Rule: "image build"}
}

// dialNotHost dials like the proxy does, but refuses loopback, link-local,
// multicast and unspecified addresses. It checks the address actually
// dialed, so a name that resolves to one is refused too.
func dialNotHost(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if hostOnly(ap.Addr()) {
			return fmt.Errorf("%s is the host's own or link-local: an image build can't reach it", ap.Addr())
		}
		return nil
	}}
	return d.DialContext(ctx, network, addr)
}

// hostOnly says whether a is an address a build must not reach from the host.
func hostOnly(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified()
}
