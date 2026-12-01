package main

import (
	"bufio"
	"bytes"
	"net"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

func TestOpenURLClient(t *testing.T) {
	ln, err := net.Listen("tcp", proto.OpenURLAddr)
	if err != nil {
		t.Skipf("can't listen on %s: %v", proto.OpenURLAddr, err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	reply := "ok"
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			got <- strings.TrimSpace(line)
			c.Write([]byte(reply + "\n"))
			c.Close()
		}
	}()
	var errOut bytes.Buffer
	if code := openURL([]string{"https://cursor.com/x"}, &errOut); code != 0 || <-got != "https://cursor.com/x" {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
	reply = "error: host evil.com is not on the sandbox's allow list"
	errOut.Reset()
	if code := openURL([]string{"https://evil.com/"}, &errOut); code != 1 || !strings.Contains(errOut.String(), "allow list") {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
	<-got
	for _, args := range [][]string{nil, {"--version"}, {"a", "b"}, {"https://x/\nhttps://y/"}} {
		errOut.Reset()
		if args != nil && args[0] == "--version" {
			// an option is sent as a "link" and the host refuses it: the client doesn't interpret it
			reply = "error: only https links are opened"
		}
		if code := openURL(args, &errOut); code == 0 {
			t.Errorf("openURL(%q) succeeded", args)
		}
		select {
		case <-got:
		default:
		}
	}
}
