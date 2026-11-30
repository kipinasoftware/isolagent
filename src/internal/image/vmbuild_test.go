package image

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// A Dockerfile mistake must be reported before any disk or VM is created.
// The kernel path doesn't exist, so reaching the VM would fail differently.
func TestBuildImageChecksDockerfileFirst(t *testing.T) {
	dir := t.TempDir()
	dockerfile := filepath.Join(dir, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte("FROM debian:bookworm-slim\nADD x /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "bad.ext4")
	err := BuildImage(context.Background(), out,
		VMConfig{Kernel: filepath.Join(dir, "no-kernel"), Initrd: filepath.Join(dir, "no-initrd"), CPUs: 1, MemoryMiB: 512, DiskGiB: 1, ConsoleLog: filepath.Join(dir, "console.log")},
		Options{Dockerfile: dockerfile, Agentd: filepath.Join(dir, "no-agentd"), Log: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "line 2: unsupported instruction ADD") {
		t.Fatalf("got error %v, want the Dockerfile error", err)
	}
	for _, f := range []string{out, out + ".building", filepath.Join(dir, "console.log")} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s exists: the build went past the Dockerfile check", f)
		}
	}
}

func TestBuilderUsesNAT(t *testing.T) {
	tests := []struct {
		goos string
		want bool
	}{{"darwin", true}, {"linux", false}}
	for _, tt := range tests {
		if got := builderUsesNAT(tt.goos); got != tt.want {
			t.Errorf("builderUsesNAT(%q) = %v, want %v", tt.goos, got, tt.want)
		}
	}
}

// fakeVsock listens on a TCP port where the real one listens on a vsock port.
type fakeVsock struct {
	port uint32
	ln   net.Listener
}

func (f *fakeVsock) Listen(port uint32) (net.Listener, error) {
	f.port = port
	var err error
	f.ln, err = net.Listen("tcp", "127.0.0.1:0")
	return f.ln, err
}

// The proxy the builder's agentd forwards to: any destination is allowed, as
// through NAT on the Mac.
func TestServeBuilderProxy(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "from origin") }))
	defer origin.Close()
	host := strings.TrimPrefix(origin.URL, "http://")

	f := &fakeVsock{}
	stop, err := serveBuilderProxy(f, (&net.Dialer{}).DialContext) // relaying to a local server, not the address filter
	if err != nil {
		t.Fatal(err)
	}
	if f.port != proto.GuestPort {
		t.Errorf("listening on port %d, want %d", f.port, proto.GuestPort)
	}
	dial := func(t *testing.T) (net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", f.ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c, bufio.NewReader(c)
	}

	t.Run("CONNECT", func(t *testing.T) {
		c, br := dial(t)
		fmt.Fprintf(c, "%s\nCONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", proto.HeaderProxy, host, host)
		resp, err := http.ReadResponse(br, nil)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("CONNECT: %v, %v", resp, err)
		}
		// Through the tunnel, a plain request to the origin.
		fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host)
		resp, err = http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := io.ReadAll(resp.Body); string(body) != "from origin" {
			t.Errorf("body = %q", body)
		}
	})
	t.Run("plain HTTP with an absolute URL", func(t *testing.T) {
		c, br := dial(t)
		fmt.Fprintf(c, "%s\nGET %s/ HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", proto.HeaderProxy, origin.URL, host)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := io.ReadAll(resp.Body); string(body) != "from origin" {
			t.Errorf("body = %q", body)
		}
	})
	t.Run("other kinds of connection are closed", func(t *testing.T) {
		c, br := dial(t)
		fmt.Fprintf(c, "tunnel 1234\n")
		if _, err := br.ReadByte(); err == nil {
			t.Error("a tunnel request was served by the builder proxy")
		}
	})

	stop()
	if _, err := net.Dial("tcp", f.ln.Addr().String()); err == nil {
		t.Error("still listening after stop")
	}
}

// #19: on Linux the build proxy dials from the host, so it must not reach the
// host's own loopback services or a cloud host's metadata address.
func TestBuilderProxyRefusesHostAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "127.8.9.10": true, "::1": true, "::ffff:127.0.0.1": true,
		"169.254.169.254": true, "fe80::1": true, "0.0.0.0": true, "::": true, "224.0.0.1": true,
		"10.0.0.5": false, "192.168.1.20": false, "151.101.2.132": false, "2a04:4e42::644": false,
	} {
		if got := hostOnly(netip.MustParseAddr(addr)); got != want {
			t.Errorf("hostOnly(%s) = %v, want %v", addr, got, want)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	for _, target := range []string{ln.Addr().String(), "localhost:" + port} {
		if c, err := dialNotHost(context.Background(), "tcp", target); err == nil {
			c.Close()
			t.Errorf("dialed %s, a loopback-only listener", target)
		}
	}
}
