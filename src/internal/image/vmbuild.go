package image

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"runtime"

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
		stop, err := serveBuilderProxy(m)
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
// (proto.HeaderProxy) until stop is called. A build may reach anything, as it
// can through NAT on the Mac, so every request is allowed. Names are resolved
// here, which is why the builder needs no DNS. Requests aren't logged: the
// build's own output shows what failed.
func serveBuilderProxy(m vsockListener) (stop func(), err error) {
	ln, err := m.Listen(proto.GuestPort)
	if err != nil {
		return nil, err
	}
	p := &egress.Proxy{Policy: allowAll{}, Log: io.Discard}
	go egress.ServeGuest(ln, map[string]func(net.Conn, string){
		proto.HeaderProxy: func(c net.Conn, _ string) { p.ServeConn(c) },
	}, log.Printf)
	return func() { ln.Close() }, nil
}

type allowAll struct{}

func (allowAll) Check(string, int, bool) egress.Decision {
	return egress.Decision{Allow: true, Rule: "image build"}
}
