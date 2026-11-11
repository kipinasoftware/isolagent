package egress

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Entry is one line of a sandbox's egress log.
type Entry struct {
	Time    time.Time
	Verdict string // ALLOW, DENY or ERROR (allowed, but the destination couldn't be reached)
	Method  string // CONNECT, GET, ...
	Dest    string // host:port
	Rule    string // the rule that allowed it
	Reason  string // why it was denied, or what failed
}

// Format renders an entry as one log line:
//
//	2026-10-11T12:00:00.123Z ALLOW CONNECT api.github.com:443 rule=.github.com
//	2026-10-11T12:00:01.456Z DENY  CONNECT example.com:443 reason="no rule matches example.com"
//
// Method, Dest and Rule go through field: Dest can come straight from the
// guest (a tunnel header, a Host header), and the log is printed to terminals.
func (e Entry) Format() string {
	s := fmt.Sprintf("%s %-5s %s %s", e.Time.UTC().Format("2006-01-02T15:04:05.000Z"), e.Verdict, field(e.Method), field(e.Dest))
	if e.Rule != "" {
		s += " rule=" + field(e.Rule)
	}
	if e.Reason != "" {
		s += " reason=" + strconv.Quote(e.Reason)
	}
	return s
}

// field makes s safe as one space-separated log field: control characters
// (which a terminal acts on), spaces (which would split the field) and
// backslashes become \xNN. Ordinary hosts, methods and rules are unchanged.
func field(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r <= ' ' || r == '\\' || r == 0x7f || r >= 0x80 && r < 0xa0 {
			fmt.Fprintf(&b, "\\x%02x", r)
		} else {
			b.WriteRune(r) // invalid UTF-8 arrives as U+FFFD, which prints harmlessly
		}
	}
	return b.String()
}

// ParseEntry reads a line written by Format.
func ParseEntry(line string) (Entry, error) {
	f := strings.Fields(line)
	if len(f) < 4 {
		return Entry{}, fmt.Errorf("not an egress log line: %q", line)
	}
	t, err := time.Parse("2006-01-02T15:04:05.000Z", f[0])
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Time: t, Verdict: f[1], Method: f[2], Dest: f[3]}
	rest := strings.Join(f[4:], " ")
	if r, ok := strings.CutPrefix(rest, "rule="); ok {
		e.Rule, _, _ = strings.Cut(r, " ")
		rest = strings.TrimPrefix(strings.TrimPrefix(r, e.Rule), " ")
	}
	if q, ok := strings.CutPrefix(rest, "reason="); ok {
		if e.Reason, err = strconv.Unquote(q); err != nil {
			return Entry{}, fmt.Errorf("bad reason in %q: %w", line, err)
		}
	}
	return e, nil
}
