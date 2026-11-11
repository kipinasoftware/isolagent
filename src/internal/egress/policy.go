// Package egress is a sandbox's only way out: a policy over destination names
// and ports, and the proxy on the Mac that enforces it and logs every request.
package egress

import (
	"fmt"
	"net"
	"strings"
)

// Policy decides which destinations a sandbox may reach. Rules are domain
// names, the allow list of a settings file: "example.com" allows exactly
// that name, and ".example.com" allows example.com and all its subdomains.
// A rule starting with ! denies instead ("!gist.github.com", "!.example.com"),
// and a deny wins over any allow, whatever the order. Everything not allowed
// is denied.
type Policy struct {
	Source string   // where the rules came from, for messages
	rules  []string // allow rules in list order, lower case
	denies []string // deny rules, without the !
}

// Decision is the verdict for one destination.
type Decision struct {
	Allow  bool
	Rule   string // the rule that allowed it; empty when denied
	Reason string // why it was denied; empty when allowed
}

// NewPolicy builds a policy from rules (see Policy). Anything that isn't a
// plain domain name, optionally with a leading dot or !, is an error naming
// the entry: a wildcard or a URL that silently matched nothing would be worse.
func NewPolicy(rules []string, source string) (*Policy, error) {
	p := &Policy{Source: source}
	for i, s := range rules {
		s = strings.TrimSpace(s)
		deny := strings.HasPrefix(s, "!")
		rule, err := parseRule(strings.TrimPrefix(s, "!"))
		if err != nil {
			return nil, fmt.Errorf("%s: allow[%d]: %w", source, i, err)
		}
		if deny {
			p.denies = append(p.denies, rule)
		} else {
			p.rules = append(p.rules, rule)
		}
	}
	return p, nil
}

// parseRule normalizes one rule: example.com or .example.com, lower case.
func parseRule(s string) (string, error) {
	rule := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if !validName(strings.TrimPrefix(rule, ".")) {
		return "", fmt.Errorf("%q is not a domain name (use example.com or .example.com)", s)
	}
	return rule, nil
}

// validName accepts host names: letters, digits, hyphens and inner dots.
func validName(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// Check decides whether a sandbox may reach host:port. A CONNECT tunnel may
// only go to port 443 and plain HTTP only to port 80, so an allowed name
// can't be used to reach, say, an SSH server on the same host.
func (p *Policy) Check(host string, port int, connect bool) Decision {
	return p.check(host, port, connect, nil)
}

// check is Check with extra allow rules, which file denies still beat.
func (p *Policy) check(host string, port int, connect bool, extra []string) Decision {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return Decision{Reason: "IP addresses aren't allowed, only names"}
	}
	// Only plain names get to the rules: the dialer parses more than ParseIP
	// does, e.g. a zoned IPv6 literal like [::ffff:127.0.0.1%.github.com],
	// which would otherwise match a .github.com rule and be dialed as an IP.
	if !validName(host) {
		return Decision{Reason: "not a host name"}
	}
	if deny := match(p.denies, host); deny != "" {
		return Decision{Reason: "denied by rule !" + deny}
	}
	rule := match(p.rules, host)
	if rule == "" {
		if r := match(extra, host); r != "" {
			rule = "allow:" + r // added with isolagent allow
		}
	}
	switch {
	case rule == "":
		return Decision{Reason: "no rule matches " + host}
	case connect && port != 443:
		return Decision{Reason: fmt.Sprintf("tunnels (CONNECT) only go to port 443, not %d", port)}
	case !connect && port != 80:
		return Decision{Reason: fmt.Sprintf("plain HTTP only goes to port 80, not %d", port)}
	}
	return Decision{Allow: true, Rule: rule}
}

func match(rules []string, host string) string {
	for _, r := range rules {
		if r == host || (strings.HasPrefix(r, ".") && (host == r[1:] || strings.HasSuffix(host, r))) {
			return r
		}
	}
	return ""
}
