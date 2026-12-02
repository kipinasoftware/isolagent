package instance

import (
	"errors"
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
	virtioFS(t)
	dir := t.TempDir()
	claudeMD := filepath.Join(dir, "CLAUDE.md")
	os.WriteFile(claudeMD, []byte("my instructions"), 0o644)
	p := &Plan{
		Shares:    []Share{{"work", "/Users/me/project", "/work", false}, {"gitmain", "/Users/me/main/.git", "/Users/me/main/.git", false}, {"state", "/state", "/home/claude/.claude-data", false}, {"ro0", "/Users/me/data", "/Users/me/data", true}},
		Overlays:  []Overlay{{"/work/.git", "gitdir: /x\n"}},
		GitConfig: []GitSetting{{"safe.directory", "*"}},
		Files:     []File{{claudeMD, "/home/claude/.host-claude/CLAUDE.md"}},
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
		got = append(got, fmt.Sprintf("%s %v", map[string]string{mountScript: "mount", pushScript: "push", hostsScript: "hosts", overlayScript: "overlay", gitConfigScript: "git"}[s.h.Argv[2]], s.h.Argv[4:]))
	}
	want := []string{
		"hosts []",
		"mount [work /work rw]",
		"mount [gitmain /Users/me/main/.git rw]",
		"mount [state /home/claude/.claude-data rw]",
		"mount [ro0 /Users/me/data ro]",
		"overlay [/work/.git 0]",
		"git [safe.directory *]",
		"push [/home/claude/.host-claude/CLAUDE.md]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sessions:\n got  %q\n want %q", got, want)
	}
	if g.sessions[5].stdin != "gitdir: /x\n" || g.sessions[7].stdin != "my instructions" {
		t.Errorf("overlaid %q, pushed %q", g.sessions[5].stdin, g.sessions[7].stdin)
	}
}

func TestSetupFailures(t *testing.T) {
	virtioFS(t)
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

// virtioFS makes Setup mount shares as on macOS and Linux for one test.
func virtioFS(t *testing.T) {
	old := plan9Shares
	plan9Shares = false
	t.Cleanup(func() { plan9Shares = old })
}

// fakeAgent is a fakeGuest whose agentd takes control requests too.
type fakeAgent struct {
	fakeGuest
	features []string
	calls    []string
	fail     string // a share name whose mount9p fails
}

func (a *fakeAgent) Hello() proto.Hello { return proto.Hello{Features: a.features} }

func (a *fakeAgent) Call(op string, argv ...string) (proto.Response, error) {
	a.calls = append(a.calls, fmt.Sprintf("%s %v", op, argv))
	if len(argv) > 0 && argv[0] == a.fail {
		return proto.Response{Exit: -1, Error: "no such share"}, errors.New("no such share")
	}
	return proto.Response{}, nil
}

// On Windows, shares are Plan 9 ones, which agentd mounts: mount(8) can't.
func TestSetupPlan9(t *testing.T) {
	old := plan9Shares
	plan9Shares = true
	t.Cleanup(func() { plan9Shares = old })
	p := &Plan{
		Shares:   []Share{{"work", `C:\p`, "/work", false}, {"ro0", `C:\data`, "/c/data", true}},
		Overlays: []Overlay{{"/work/.git", "gitdir: /x\n"}},
	}

	a := &fakeAgent{features: []string{proto.FeatureStderr, proto.FeaturePlan9}}
	if err := Setup(a, p, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mount9p [work /work rw]", "mount9p [ro0 /c/data ro]"}; !slices.Equal(a.calls, want) {
		t.Errorf("calls %q, want %q", a.calls, want)
	}
	// /etc/hosts before, the overlay after: still sessions.
	if len(a.sessions) != 2 || a.sessions[0].h.Argv[2] != hostsScript || a.sessions[1].h.Argv[2] != overlayScript {
		t.Errorf("sessions %+v", a.sessions)
	}

	a = &fakeAgent{features: []string{proto.FeaturePlan9}, fail: "ro0"}
	if err := Setup(a, p, io.Discard); err == nil || err.Error() != "mount ro0 at /c/data: no such share" {
		t.Errorf("failing mount: %v", err)
	}
	if err := Setup(&fakeAgent{}, p, io.Discard); err == nil || !strings.Contains(err.Error(), "rebuild") {
		t.Errorf("agentd without plan9: %v", err)
	}
	if err := Setup(&fakeGuest{}, p, io.Discard); err == nil || !strings.Contains(err.Error(), "Plan 9") {
		t.Errorf("guest without control requests: %v", err)
	}
}
