// Package openurl opens a link a program in the sandbox asked for in the
// host's browser (proto.HeaderOpenURL). The guest is untrusted, so a link is
// opened only when it is an https URL whose host the sandbox's egress policy
// allows, and not too often.
package openurl

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kipinasoftware/isolagent/internal/egress"
)

// MaxURL caps a link's length, the same order as browsers' own limits.
const MaxURL = 8192

// MinInterval is how soon after one link another may be opened. The same link
// again within RepeatWindow is answered without opening it twice.
const (
	MinInterval  = 2 * time.Second
	RepeatWindow = 10 * time.Second
)

// Opener answers the guest's open-URL requests.
type Opener struct {
	Policy egress.Checker                     // the sandbox's egress policy: hosts it allows may be opened
	Open   func(link string) error            // opens link in the host's browser; HostOpen
	Note   func(link, verdict, reason string) // records each request (the egress log)
	Now    func() time.Time                   // time.Now, for tests

	mu       sync.Mutex
	lastAt   time.Time
	lastLink string
}

// HostOpen opens link with the host's own opener: open on macOS, xdg-open
// elsewhere. link has been checked to start with "https://", so it can't be
// taken for an option.
func HostOpen(link string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, link)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // xdg-open may stay around while the browser starts; don't block the guest on it
	return nil
}

// Check says whether link may be opened: an https URL with a host, no user
// info, and a host the egress policy allows. The error says why not.
func (o *Opener) Check(link string) (*url.URL, error) {
	if len(link) > MaxURL {
		return nil, errors.New("link too long")
	}
	if strings.ContainsAny(link, "\r\n\x00") {
		return nil, errors.New("not a single-line link")
	}
	u, err := url.Parse(link)
	if err != nil {
		return nil, errors.New("not a valid URL")
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("only https links are opened, not %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("no host in the link")
	}
	if u.User != nil {
		return nil, errors.New("links with a user name or password are not opened")
	}
	port := 443
	if p := u.Port(); p != "" && p != "443" {
		return nil, fmt.Errorf("port %s: only the https port is allowed", p)
	}
	if d := o.Policy.Check(strings.ToLower(u.Hostname()), port, true); !d.Allow {
		return nil, fmt.Errorf("host %s is not on the sandbox's allow list", u.Hostname())
	}
	return u, nil
}

// handle decides about one request and opens the link. The reply starts with
// "ok" or "error".
func (o *Opener) handle(link string) string {
	if _, err := o.Check(link); err != nil {
		o.note(link, "DENY", err.Error())
		return "error: " + err.Error()
	}
	now := o.now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if link == o.lastLink && now.Sub(o.lastAt) < RepeatWindow {
		o.note(link, "SKIP", "same link opened a moment ago")
		return "ok: already opened"
	}
	if !o.lastAt.IsZero() && now.Sub(o.lastAt) < MinInterval {
		o.note(link, "DENY", "too many links, one every "+MinInterval.String())
		return "error: too many links at once; try again in a moment"
	}
	o.lastAt, o.lastLink = now, link
	if err := o.Open(link); err != nil {
		o.note(link, "FAIL", err.Error())
		return "error: the host could not open it: " + err.Error()
	}
	o.note(link, "OPEN", "")
	return "ok"
}

func (o *Opener) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Opener) note(link, verdict, reason string) {
	if o.Note != nil {
		o.Note(link, verdict, reason)
	}
}

// ServeConn reads one link (a line) from the guest and answers with one line.
func (o *Opener) ServeConn(c net.Conn, _ string) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReaderSize(c, MaxURL+2).ReadString('\n')
	if err != nil && line == "" {
		return
	}
	fmt.Fprintln(c, o.handle(strings.TrimRight(line, "\r\n")))
}
