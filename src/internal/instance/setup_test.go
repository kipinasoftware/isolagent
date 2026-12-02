package instance

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

type fakeGuest struct {
	sessions []session
	failOn   int // 1-based session number that fails; 0 = none
}

type session struct {
	h     proto.SessionHeader
	stdin string
}

func (g *fakeGuest) Run(h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error) {
	s := session{h: h}
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		s.stdin = string(b)
	}
	g.sessions = append(g.sessions, s)
	if len(g.sessions) == g.failOn {
		return 32, nil
	}
	return 0, nil
}

func TestSetup(t *testing.T) {
	dir := t.TempDir()
	claudeMD := filepath.Join(dir, "CLAUDE.md")
	os.WriteFile(claudeMD, []byte("my instructions"), 0o644)
	p := &Plan{
		Shares:   []Share{{"work", "/Users/me/project", "/work", false}, {"gitmain", "/Users/me/main/.git", "/Users/me/main/.git", false}, {"state", "/state", "/home/claude/.claude-data", false}, {"ro0", "/Users/me/data", "/Users/me/data", true}},
		Overlays: []Overlay{{"/work/.git", "gitdir: /x\n"}},
		Files:    []File{{claudeMD, "/home/claude/.host-claude/CLAUDE.md"}},
	}
	g := &fakeGuest{}
	if err := Setup(g, p, io.Discard); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, s := range g.sessions {
		if s.h.User != "root" || s.h.Cwd != "/" || s.h.Root != "" || s.h.Argv[0] != "/bin/sh" {
			t.Errorf("session not an explicit root helper: %+v", s.h)
		}
		got = append(got, fmt.Sprintf("%s %v", map[string]string{mountScript: "mount", pushScript: "push", hostsScript: "hosts", overlayScript: "overlay"}[s.h.Argv[2]], s.h.Argv[4:]))
	}
	want := []string{
		"hosts []",
		"mount [work /work rw]",
		"mount [gitmain /Users/me/main/.git rw]",
		"mount [state /home/claude/.claude-data rw]",
		"mount [ro0 /Users/me/data ro]",
		"overlay [/work/.git 0]",
		"push [/home/claude/.host-claude/CLAUDE.md]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sessions:\n got  %q\n want %q", got, want)
	}
	if g.sessions[5].stdin != "gitdir: /x\n" || g.sessions[6].stdin != "my instructions" {
		t.Errorf("overlaid %q, pushed %q", g.sessions[5].stdin, g.sessions[6].stdin)
	}
}

func TestSetupFailures(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f")
	os.WriteFile(f, []byte("x"), 0o644)
	p := &Plan{Shares: []Share{{"work", "/w", "/work", false}, {"state", "/s", "/state", false}}, Files: []File{{f, "/g/f"}}}
	tests := []struct {
		failOn int
		want   string
	}{
		{1, "/etc/hosts: exited with 32"},
		{2, "mount work at /work: exited with 32"},
		{3, "mount state at /state: exited with 32"},
		{4, "push " + f + ": exited with 32"},
	}
	for _, tt := range tests {
		g := &fakeGuest{failOn: tt.failOn}
		err := Setup(g, p, io.Discard)
		if err == nil || err.Error() != tt.want {
			t.Errorf("failing session %d: got %v, want %q", tt.failOn, err, tt.want)
		}
		if len(g.sessions) != tt.failOn {
			t.Errorf("setup went on after a failure: %d sessions", len(g.sessions))
		}
	}
	// A host file that vanished between planning and setup is reported, not skipped.
	if err := Setup(&fakeGuest{}, &Plan{Files: []File{{filepath.Join(dir, "gone"), "/g"}}}, io.Discard); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("missing host file: %v", err)
	}
}

func TestVMShares(t *testing.T) {
	p := &Plan{Shares: []Share{{"work", "/Users/me/p", "/work", false}, {"ro0", "/Users/me/data", "/Users/me/data", true}}}
	got := p.VMShares()
	if len(got) != 2 || got[0].Tag != "work" || got[0].Path != "/Users/me/p" || got[0].ReadOnly || got[1].Tag != "ro0" || !got[1].ReadOnly {
		t.Errorf("got %+v", got)
	}
}

func TestPushContent(t *testing.T) {
	g := &fakeGuest{}
	if err := PushContent(g, "/home/claude/.aws/config", strings.NewReader("[default]\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	s := g.sessions[0]
	if s.h.User != "root" || s.h.Argv[2] != pushScript || s.h.Argv[4] != "/home/claude/.aws/config" || s.stdin != "[default]\n" {
		t.Errorf("session %+v stdin %q", s.h, s.stdin)
	}
}

func TestTrustCA(t *testing.T) {
	g := &fakeGuest{}
	if err := TrustCA(g, []byte("-----BEGIN CERTIFICATE-----"), io.Discard); err != nil {
		t.Fatal(err)
	}
	s := g.sessions[0]
	if s.h.User != "root" || s.h.Argv[2] != trustScript || s.h.Argv[4] != CAPath || !strings.Contains(s.stdin, "BEGIN CERTIFICATE") {
		t.Errorf("session %+v stdin %q", s.h, s.stdin)
	}
	if err := TrustCA(&fakeGuest{failOn: 1}, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "trust the isolagent CA") {
		t.Errorf("failure: %v", err)
	}
}
