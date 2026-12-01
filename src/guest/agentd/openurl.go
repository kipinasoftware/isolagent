package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// openURL is "agentd open-url <url>": it asks the host, through agentd's
// listener at proto.OpenURLAddr, to open the link in its browser. The result
// is on stderr, and the exit code is 0 when the host opened (or already had
// opened) the link. Whatever the one argument is goes to the host, which opens
// only https links to hosts the sandbox may reach.
func openURL(args []string, stderr io.Writer) int {
	if len(args) != 1 || strings.ContainsAny(args[0], "\r\n") {
		fmt.Fprintln(stderr, "usage: open-url <https URL>")
		return 2
	}
	c, err := net.DialTimeout("tcp", proto.OpenURLAddr, 5*time.Second)
	if err != nil {
		fmt.Fprintf(stderr, "open-url: can't reach the host: %v\n", err)
		return 1
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := fmt.Fprintln(c, args[0]); err != nil {
		fmt.Fprintf(stderr, "open-url: %v\n", err)
		return 1
	}
	reply, err := bufio.NewReader(c).ReadString('\n')
	reply = strings.TrimSpace(reply)
	if reply == "" && err != nil {
		fmt.Fprintf(stderr, "open-url: no answer from the host: %v\n", err)
		return 1
	}
	if strings.HasPrefix(reply, "ok") {
		return 0
	}
	fmt.Fprintf(stderr, "open-url: %s\n", reply)
	return 1
}
