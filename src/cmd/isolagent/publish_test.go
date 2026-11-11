package main

import (
	"bufio"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParsePublish(t *testing.T) {
	tests := []struct {
		spec       string
		mac, guest int
		wantErr    bool
	}{
		{"8080:3000", 8080, 3000, false},
		{"3000", 3000, 3000, false},
		{"0:3000", 0, 0, true},
		{"8080:70000", 0, 0, true},
		{"127.0.0.1:8080:3000", 0, 0, true}, // always 127.0.0.1: no address to choose
		{"http", 0, 0, true},
		{"", 0, 0, true},
	}
	for _, tt := range tests {
		mac, guest, err := parsePublish(tt.spec)
		if (err != nil) != tt.wantErr || mac != tt.mac || guest != tt.guest {
			t.Errorf("parsePublish(%q) = %d, %d, %v", tt.spec, mac, guest, err)
		}
	}
}

// fakeGuest stands in for agentd's publish port: it reads the guest port
// line and answers with "guest port <n>".
func fakeGuest() (net.Conn, error) {
	host, guest := net.Pipe()
	go func() {
		defer guest.Close()
		line, _ := bufio.NewReader(guest).ReadString('\n')
		io.WriteString(guest, "guest port "+line)
	}()
	return host, nil
}

// freePort returns a Mac port nothing listens on right now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestPublisher(t *testing.T) {
	p := newPublisher(fakeGuest, nil)
	defer p.stop()
	macPort := freePort(t)
	mac := strconv.Itoa(macPort)
	if err := p.publish(mac + ":3000"); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+mac)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if got, _ := io.ReadAll(c); string(got) != "guest port 3000\n" {
		t.Errorf("client got %q", got)
	}

	if err := p.publish(mac + ":3000"); err != nil {
		t.Errorf("same pair again: %v", err)
	}
	if err := p.publish(mac + ":4000"); err == nil {
		t.Error("a second guest port on the same Mac port was accepted")
	}
	if want := []string{"127.0.0.1:" + mac + " -> sandbox port 3000"}; !slices.Equal(p.list(), want) {
		t.Errorf("list %q", p.list())
	}
	// Only loopback: the port isn't open on the Mac's other addresses.
	if p.ports[macPort].ln.Addr().(*net.TCPAddr).IP.String() != "127.0.0.1" {
		t.Errorf("listening on %v", p.ports[macPort].ln.Addr())
	}

	p.stop()
	if c, err := net.Dial("tcp", "127.0.0.1:"+mac); err == nil {
		c.Close()
		t.Error("still listening after stop")
	}
}

// A Mac port someone else already uses is reported, not taken over.
func TestPublishPortInUse(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := newPublisher(fakeGuest, nil)
	defer p.stop()
	if err := p.publish(strconv.Itoa(busy.Addr().(*net.TCPAddr).Port) + ":3000"); err == nil {
		t.Error("published on a port in use")
	}
	if len(p.list()) != 0 {
		t.Errorf("list %q", p.list())
	}
}

func TestPortSpecs(t *testing.T) {
	var p portSpecs
	if err := p.Set("8080:3000"); err != nil {
		t.Fatal(err)
	}
	if err := p.Set("x"); err == nil {
		t.Error("bad -p accepted")
	}
	if len(p) != 1 || p[0] != "8080:3000" {
		t.Errorf("got %q", p)
	}
}

// A Mac port in tunnel_ports is refused: every sandbox can tunnel to it, so
// publishing there would hand this sandbox's service to the others.
func TestPublishRefusesTunnelPort(t *testing.T) {
	p := newPublisher(fakeGuest, map[int]bool{8080: true})
	defer p.stop()
	err := p.publish("8080:3000")
	if err == nil || !strings.Contains(err.Error(), "tunnel_ports") || !strings.Contains(err.Error(), "-p <port>:3000") {
		t.Errorf("got %v", err)
	}
	if len(p.list()) != 0 {
		t.Errorf("list %q", p.list())
	}
	// The guest side may be any port; only the Mac port matters.
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	if err := p.publish(strconv.Itoa(port) + ":8080"); err != nil {
		t.Errorf("Mac port %d to guest 8080: %v", port, err)
	}
}
