//go:build !windows

package main

import (
	"bufio"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestForward(t *testing.T) {
	// The fake host reads the header line, then echoes everything back in upper case.
	headers := make(chan string, 1)
	dial := func() (net.Conn, error) {
		guestEnd, hostEnd := net.Pipe()
		go func() {
			defer hostEnd.Close()
			br := bufio.NewReader(hostEnd)
			h, _ := br.ReadString('\n')
			headers <- h
			buf := make([]byte, 64)
			for {
				n, err := br.Read(buf)
				for i := range n {
					if buf[i] >= 'a' && buf[i] <= 'z' {
						buf[i] -= 32
					}
				}
				hostEnd.Write(buf[:n])
				if err != nil {
					return
				}
			}
		}()
		return guestEnd, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go serveForward(ln, "proxy", dial)

	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "connect me\n")
	if line, _ := bufio.NewReader(c).ReadString('\n'); line != "CONNECT ME\n" {
		t.Errorf("relayed %q", line)
	}
	if h := <-headers; h != "proxy\n" {
		t.Errorf("header %q", h)
	}
}

// When the host can't be reached, the program's connection is closed rather than left hanging.
func TestForwardHostDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go serveForward(ln, "proxy", func() (net.Conn, error) { return nil, io.ErrClosedPipe })
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("read got %v, want EOF", err)
	}
}

func TestOpenTunnels(t *testing.T) {
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	headers := make(chan string, 2)
	dial := func() (net.Conn, error) {
		guestEnd, hostEnd := net.Pipe()
		go func() {
			defer hostEnd.Close()
			h, _ := bufio.NewReader(hostEnd).ReadString('\n')
			headers <- h
		}()
		return guestEnd, nil
	}
	p := strconv.Itoa(port)
	if err := openTunnels([]string{p}, dial); err != nil {
		t.Fatal(err)
	}
	if err := openTunnels([]string{p}, dial); err != nil { // asked again: already open, not an error
		t.Errorf("second open: %v", err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case h := <-headers:
		if h != "tunnel "+p+"\n" {
			t.Errorf("header %q", h)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no connection reached the host")
	}
	if err := openTunnels([]string{"0", "notaport", "70000"}, dial); err == nil {
		t.Error("bad ports accepted")
	}
}

func TestServePublished(t *testing.T) {
	// The guest's server: echoes one line back.
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		for {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			io.WriteString(c, "echo "+line)
			c.Close()
		}
	}()
	port := strconv.Itoa(srv.Addr().(*net.TCPAddr).Port)
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedPort := strconv.Itoa(closed.Addr().(*net.TCPAddr).Port)
	closed.Close()

	tests := []struct{ name, send, want string }{
		// Header and the client's first bytes in one write: the bytes read along with the header still arrive.
		{"relayed", port + "\nhi\n", "echo hi\n"},
		{"nothing listening", closedPort + "\nhi\n", ""},
		{"not a number", "http\nhi\n", ""},
		{"out of range", "70000\nhi\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, guest := net.Pipe()
			go servePublished(guest)
			host.SetDeadline(time.Now().Add(5 * time.Second))
			io.WriteString(host, tt.send)
			got, err := io.ReadAll(host)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
