package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const sampleLog = `2026-10-11T09:39:13.516Z ALLOW CONNECT api.github.com:443 rule=.github.com
2026-10-11T09:39:13.625Z DENY  CONNECT example.com:443 reason="no rule matches example.com"
2026-10-11T09:39:14.516Z ALLOW CONNECT api.github.com:443 rule=.github.com
2026-10-11T09:39:15.000Z ERROR CONNECT x.github.com:443 rule=.github.com reason="dial tcp: lookup x.github.com: no such host"
2026-10-11T09:39:16.516Z ALLOW CONNECT api.github.com:443 rule=.github.com
not a log line
`

func TestColorize(t *testing.T) {
	lines := strings.Split(sampleLog, "\n")
	for i, want := range []string{green, red, green, yellow} {
		if got := colorize(lines[i]); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, reset) {
			t.Errorf("line %d colored %q", i, got)
		}
	}
	if got := colorize("not a log line"); got != "not a log line" {
		t.Errorf("an unknown line was changed: %q", got)
	}
}

func TestSummarize(t *testing.T) {
	var out bytes.Buffer
	if err := summarize(strings.NewReader(sampleLog), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines:\n%s", len(lines), out.String())
	}
	want := []string{"COUNT VERDICT", "3 ALLOW", "1 DENY", "1 ERROR"} // most frequent first, then by destination
	for i, w := range want {
		if f := strings.Fields(lines[i]); strings.Join(f[:2], " ") != w {
			t.Errorf("line %d = %q, want its first columns to be %q", i, lines[i], w)
		}
	}
	for _, w := range []string{"api.github.com:443", ".github.com", "no rule matches example.com", "no such host"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("summary lacks %q:\n%s", w, out.String())
		}
	}
}

func TestEgressLogPath(t *testing.T) {
	home, config := t.TempDir(), "/cfg"
	project := filepath.Join(home, "git", "my-repo")
	got, err := egressLogPath([]string{project}, "claude-sandbox", home, config, cfgFor(home))
	if err != nil || got != filepath.FromSlash("/cfg/isolagent/instances/claude-sandbox-my-repo/egress.log") {
		t.Errorf("got %s, %v", got, err)
	}
	// From the home dir, the sandbox works on ~/sandbox, and the log is named after it.
	if got, _ := egressLogPath([]string{home}, "claude-sandbox", home, config, cfgFor(home)); got != filepath.FromSlash("/cfg/isolagent/instances/claude-sandbox-sandbox/egress.log") {
		t.Errorf("home: %s", got)
	}
	if got, _ := egressLogPath([]string{"claude-sandbox-other"}, "claude-sandbox", home, config, cfgFor(home)); got != filepath.FromSlash("/cfg/isolagent/instances/claude-sandbox-other/egress.log") {
		t.Errorf("by instance name: %s", got)
	}
	for _, bad := range [][]string{{"a", "b"}} {
		if _, err := egressLogPath(bad, "claude-sandbox", home, config, cfgFor(home)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := egressLogPath(nil, "nope", home, config, cfgFor(home)); err == nil {
		t.Error("unknown flavor accepted")
	}
}

// syncBuf is written by follow's goroutine and read by the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestFollow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "egress.log")
	os.WriteFile(path, []byte(strings.Split(sampleLog, "\n")[0]+"\n"), 0o600)
	f, _ := os.Open(path)
	defer f.Close()
	var out syncBuf
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { follow(f, &out, false, stop); close(done) }()

	// A line written in two pieces, as a busy sandbox might, comes out whole.
	w, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	io.WriteString(w, "2026-10-11T09:40:00.000Z DENY  GET ")
	time.Sleep(300 * time.Millisecond)
	io.WriteString(w, "e.com:80 reason=\"x\"\n")
	w.Close()

	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(out.String(), "e.com:80") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	close(stop)
	<-done
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || lines[1] != `2026-10-11T09:40:00.000Z DENY  GET e.com:80 reason="x"` {
		t.Errorf("followed:\n%s", out.String())
	}
}

func TestEgressLogPathAnyFlavor(t *testing.T) {
	home, config := t.TempDir(), t.TempDir()
	project := filepath.Join(home, "repo")
	os.MkdirAll(project, 0o755)
	// "Any flavor" is what's in flavors_dir (home, in cfgFor).
	os.Mkdir(filepath.Join(home, "claude-sandbox"), 0o755)
	os.Mkdir(filepath.Join(home, "opencode-sandbox"), 0o755)
	oc := filepath.Join(config, "isolagent/instances/opencode-sandbox-repo/egress.log")
	os.MkdirAll(filepath.Dir(oc), 0o700)
	os.WriteFile(oc, []byte("x\n"), 0o600)
	if got, _ := egressLogPath([]string{project}, "", home, config, cfgFor(home)); got != oc {
		t.Errorf("got %s, want the opencode log, the only one that exists", got)
	}
	cl := filepath.Join(config, "isolagent/instances/claude-sandbox-repo/egress.log")
	os.MkdirAll(filepath.Dir(cl), 0o700)
	os.WriteFile(cl, []byte("x\n"), 0o600)
	future := time.Now().Add(time.Minute)
	os.Chtimes(cl, future, future)
	if got, _ := egressLogPath([]string{project}, "", home, config, cfgFor(home)); got != cl {
		t.Errorf("got %s, want the newer claude log", got)
	}
	if got, _ := egressLogPath([]string{project}, "opencode-sandbox", home, config, cfgFor(home)); got != oc {
		t.Errorf("-flavor opencode-sandbox: got %s", got)
	}
}

// egress-log shows control characters as text, both in a log written before
// the log escaped them and in a reason, which -summary prints unquoted.
func TestEgressLogViewersEscape(t *testing.T) {
	raw := "2026-11-11T10:00:00.000Z DENY  TUNNEL localhost:1\x1b[2K reason=\"not a configured tunnel port\"\n" +
		"2026-11-11T10:00:01.000Z DENY  CONNECT x.example:443 reason=\"no rule matches \\x1b[1Ax.example\"\n"
	var out strings.Builder
	stop := make(chan struct{})
	close(stop)
	follow(strings.NewReader(raw), &out, true, stop)
	var sum strings.Builder
	if err := summarize(strings.NewReader(raw), &sum); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"follow": out.String(), "summary": sum.String()} {
		// follow's own color codes are ESC too: strip them before looking for raw ones.
		for _, c := range []string{red, green, yellow, reset} {
			got = strings.ReplaceAll(got, c, "")
		}
		if strings.Contains(got, "\x1b") {
			t.Errorf("%s printed a raw ESC:\n%q", name, got)
		}
		if !strings.Contains(got, `\x1b[`) {
			t.Errorf("%s lost the escaped text:\n%q", name, got)
		}
	}
}
