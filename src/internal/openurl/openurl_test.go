package openurl

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/egress"
)

func policy(t *testing.T, rules ...string) *egress.Policy {
	t.Helper()
	p, err := egress.NewPolicy(rules, "test")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheck(t *testing.T) {
	o := &Opener{Hosts: policy(t, ".cursor.com", "example.org"), Policy: policy(t, ".cursor.com", "example.org", "github.com")}
	long := "https://cursor.com/" + strings.Repeat("a", MaxURL)
	for _, tc := range []struct {
		link string
		ok   bool
	}{
		{"https://cursor.com/loginDeepControl?challenge=x&uuid=y", true},
		{"https://www.cursor.com/x", true},
		{"https://CURSOR.com/x", true},
		{"https://example.org:443/", true},
		{"http://cursor.com/", false},  // not https
		{"file:///etc/passwd", false},  // not https
		{"javascript:alert(1)", false}, // not https
		{"cursor://anysphere.cursor-retrieval/x", false},
		{"https://evil.example.com/", false},     // not allowed
		{"https://example.org.evil.com/", false}, // suffix trick
		{"https://cursor.com@evil.com/", false},  // user info
		{"https://evil.com@cursor.com/", false},  // user info, even toward an allowed host
		{"https://cursor.com:8443/", false},      // other port
		{"https:///path", false},                 // no host
		{"https://cursor.com/\nx", false},        // newline
		{"-https://cursor.com/", false},
		{"", false},
		{long, false},
	} {
		_, err := o.Check(tc.link)
		if (err == nil) != tc.ok {
			t.Errorf("Check(%.60q) = %v, want ok=%v", tc.link, err, tc.ok)
		}
	}
}

func TestHandleLimits(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var opened, notes []string
	o := &Opener{
		Hosts: policy(t, "cursor.com"), Policy: policy(t, "cursor.com"),
		Open: func(l string) error { opened = append(opened, l); return nil },
		Note: func(l, v, r string) { notes = append(notes, v) },
		Now:  func() time.Time { return now },
	}
	a, b := "https://cursor.com/a", "https://cursor.com/b"
	if got := o.handle(a); got != "ok" {
		t.Fatalf("first: %q", got)
	}
	if got := o.handle(a); !strings.HasPrefix(got, "ok") || len(opened) != 1 {
		t.Fatalf("repeat: %q, opened %v", got, opened)
	}
	now = now.Add(time.Second)
	if got := o.handle(b); !strings.HasPrefix(got, "error") || len(opened) != 1 {
		t.Fatalf("too soon: %q, opened %v", got, opened)
	}
	now = now.Add(MinInterval)
	if got := o.handle(b); got != "ok" || len(opened) != 2 {
		t.Fatalf("after the interval: %q, opened %v", got, opened)
	}
	if got := o.handle("https://evil.com/"); !strings.HasPrefix(got, "error") || len(opened) != 2 {
		t.Fatalf("denied host: %q", got)
	}
	if want := "OPEN SKIP DENY OPEN DENY"; strings.Join(notes, " ") != want {
		t.Fatalf("notes %v, want %s", notes, want)
	}
}

func TestOpenFailure(t *testing.T) {
	o := &Opener{Hosts: policy(t, "cursor.com"), Policy: policy(t, "cursor.com"), Open: func(string) error { return errors.New("no desktop session") }}
	if got := o.handle("https://cursor.com/"); !strings.Contains(got, "no desktop session") {
		t.Fatalf("got %q", got)
	}
}

func TestServeConn(t *testing.T) {
	var opened string
	o := &Opener{Hosts: policy(t, "cursor.com"), Policy: policy(t, "cursor.com"), Open: func(l string) error { opened = l; return nil }}
	guest, host := net.Pipe()
	go o.ServeConn(host, "")
	guest.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := guest.Write([]byte("https://cursor.com/login\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := guest.Read(buf)
	if got := strings.TrimSpace(string(buf[:n])); got != "ok" || opened != "https://cursor.com/login" {
		t.Fatalf("reply %q, opened %q", got, opened)
	}
}

// The egress allow list alone doesn't open a link: github.com may be allowed for the sandbox's
// own traffic, but a link there would open in the user's logged-in browser.
func TestHostsNeedOpenURLs(t *testing.T) {
	egressOnly := policy(t, "github.com", "cursor.com")
	for name, hosts := range map[string]*egress.Policy{"no open_urls": nil, "empty open_urls": policy(t), "other host": policy(t, "cursor.com")} {
		o := &Opener{Hosts: hosts, Policy: egressOnly}
		if _, err := o.Check("https://github.com/settings/profile"); err == nil || !strings.Contains(err.Error(), "open_urls") {
			t.Errorf("%s: github.com link: %v", name, err)
		}
	}
	// and an open_urls host the egress policy denies stays closed
	o := &Opener{Hosts: policy(t, "cursor.com"), Policy: policy(t, "example.org")}
	if _, err := o.Check("https://cursor.com/"); err == nil || !strings.Contains(err.Error(), "allow list") {
		t.Errorf("host open_urls lists but egress denies: %v", err)
	}
}

func TestNoteRedacts(t *testing.T) {
	var logged []string
	o := &Opener{Hosts: policy(t, "cursor.com"), Policy: policy(t, "cursor.com"), Open: func(string) error { return nil }, Note: func(l, v, r string) { logged = append(logged, l) }}
	o.handle("https://user:secret@cursor.com/x")               // gitleaks:allow (fake test values)
	o.handle("https://user:secret@cursor.com:99999999999/%zz") // gitleaks:allow (fake test values)
	o.handle("https://cursor.com/" + strings.Repeat("a", 1000) + "?token=1")
	for _, l := range logged {
		if strings.Contains(l, "secret") || len(l) > 400 {
			t.Errorf("logged %.80q", l)
		}
	}
	if len(logged) != 3 {
		t.Fatalf("logged %v", logged)
	}
}
