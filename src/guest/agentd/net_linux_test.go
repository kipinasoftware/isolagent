package main

import (
	"net"
	"os"
	"strings"
	"testing"
)

// Needs root on Linux, so it only really runs under make test-guest, where
// the test VM's lo starts out down.
func TestLoopbackUp(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run make test-guest")
	}
	if err := loopbackUp(); err != nil {
		t.Fatal(err)
	}
	if flags, _ := os.ReadFile("/sys/class/net/lo/flags"); strings.TrimSpace(string(flags)) != "0x9" { // UP | LOOPBACK
		t.Errorf("lo flags %s, want 0x9", flags)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("connecting over loopback: %v", err)
	}
	c.Close()
}
