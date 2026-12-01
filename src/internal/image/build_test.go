package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// fakeGuest records every session it's asked to run and answers with exit
// code 0, unless fail says otherwise.
type fakeGuest struct {
	sessions []session
	fail     func(h proto.SessionHeader) (int, error)
}

type session struct {
	h     proto.SessionHeader
	stdin string
}

func (g *fakeGuest) Run(h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error) {
	s := session{h: h}
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return 0, err
		}
		s.stdin = string(b)
	}
	g.sessions = append(g.sessions, s)
	if g.fail != nil {
		return g.fail(h)
	}
	return 0, nil
}

// script returns the shell text of a session: argv[2] of /bin/sh -c.
func (s session) script() string { return s.h.Argv[2] }

// helperArgs returns $1, $2, ... of a builder helper session.
func (s session) helperArgs() []string { return s.h.Argv[4:] }

// interpret runs a Dockerfile's instructions after FROM against a fake guest,
// with files from a temporary build directory.
func interpret(t *testing.T, base *Base, dockerfile string, files map[string]string) (*builder, *fakeGuest, error) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	g := &fakeGuest{}
	b := &builder{guest: g, log: io.Discard, context: root}
	b.fromBase(base)
	ins := parseString(t, dockerfile)
	for _, in := range ins[1:] {
		if err := b.apply(in); err != nil {
			return b, g, err
		}
	}
	return b, g, nil
}

// runs returns the RUN sessions: those whose script isn't a builder helper.
func runs(g *fakeGuest) []session {
	var out []session
	for _, s := range g.sessions {
		if len(s.h.Argv) == 3 {
			out = append(out, s)
		}
	}
	return out
}

func TestBuildEnvAndArgs(t *testing.T) {
	b, g, err := interpret(t, &Base{Env: []string{"PATH=/usr/bin:/bin"}}, `FROM x
ARG V=1.0
ENV A=a B=$A-${V}
ENV A=new C=$A
RUN echo first
ENV V=from-env PATH="/opt/bin:${PATH}"
RUN echo second
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// B sees no A (same line), C sees the old A, and PATH builds on the base image's.
	wantEnv := []string{"PATH=/opt/bin:/usr/bin:/bin", "A=new", "B=-1.0", "C=a", "V=from-env"}
	if !slices.Equal(b.env, wantEnv) {
		t.Errorf("image env:\n got  %q\n want %q", b.env, wantEnv)
	}
	r := runs(g)
	if len(r) != 2 {
		t.Fatalf("got %d RUN sessions", len(r))
	}
	// ARG values reach RUN, but an ENV of the same name wins and the ARG isn't added twice.
	if want := []string{"PATH=/usr/bin:/bin", "A=new", "B=-1.0", "C=a", "V=1.0"}; !slices.Equal(r[0].h.Env, want) {
		t.Errorf("first RUN env:\n got  %q\n want %q", r[0].h.Env, want)
	}
	if !slices.Equal(r[1].h.Env, wantEnv) {
		t.Errorf("second RUN env:\n got  %q\n want %q", r[1].h.Env, wantEnv)
	}
	if r[0].h.Root != target || r[0].script() != "echo first" || r[0].h.Argv[0] != "/bin/sh" {
		t.Errorf("RUN session = %+v", r[0].h)
	}
}

func TestBuildUserAndWorkdir(t *testing.T) {
	b, g, err := interpret(t, &Base{}, `FROM x
RUN echo as-root
WORKDIR /opt/tools
USER claude
WORKDIR /home/claude
WORKDIR sub
RUN echo as-claude
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := runs(g)
	if r[0].h.User != "" || r[0].h.Cwd != "/" {
		t.Errorf("first RUN: user %q cwd %q, want root in /", r[0].h.User, r[0].h.Cwd)
	}
	if r[1].h.User != "claude" || r[1].h.Cwd != "/home/claude/sub" {
		t.Errorf("second RUN: user %q cwd %q", r[1].h.User, r[1].h.Cwd)
	}
	// Each WORKDIR makes sure the directory exists: owned by root before USER, by claude after.
	var mkdirs [][]string
	for _, s := range g.sessions {
		if strings.Contains(s.script(), "mkdir -p \"$1\" &&") {
			mkdirs = append(mkdirs, s.helperArgs())
		}
	}
	want := [][]string{{"/opt/tools", ""}, {"/home/claude", "claude:"}, {"/home/claude/sub", "claude:"}}
	if fmt.Sprint(mkdirs) != fmt.Sprint(want) {
		t.Errorf("WORKDIR helpers got %q, want %q", mkdirs, want)
	}
	if b.workdir != "/home/claude/sub" || b.user != "claude" {
		t.Errorf("final user %q workdir %q", b.user, b.workdir)
	}
}

func TestBuildCopy(t *testing.T) {
	_, g, err := interpret(t, &Base{}, `FROM x
ARG HOME_DIR=/home/claude
COPY --chown=claude:claude zshrc ${HOME_DIR}/.zshrc
COPY --chmod=755 entrypoint.sh /usr/local/bin/
WORKDIR /etc
COPY /settings.json rel/settings.json
`, map[string]string{"zshrc": "rc", "entrypoint.sh": "#!/bin/sh", "settings.json": "{}"})
	if err != nil {
		t.Fatal(err)
	}
	var copies []session
	for _, s := range g.sessions {
		if strings.Contains(s.script(), "cat >") {
			copies = append(copies, s)
		}
	}
	want := []struct {
		args  []string
		stdin string
	}{
		{[]string{"/home/claude/.zshrc", "claude:claude", "644"}, "rc"},       // mode from the source file
		{[]string{"/usr/local/bin/entrypoint.sh", "0:0", "755"}, "#!/bin/sh"}, // dest/ adds the name; owner defaults to root
		{[]string{"/etc/rel/settings.json", "0:0", "644"}, "{}"},              // relative dest joins WORKDIR; /src is read from the build dir
	}
	if len(copies) != len(want) {
		t.Fatalf("got %d COPY sessions", len(copies))
	}
	for i, w := range want {
		c := copies[i]
		if !slices.Equal(c.helperArgs(), w.args) || c.stdin != w.stdin || c.h.Root != target || c.h.User != "" {
			t.Errorf("COPY %d: args %q stdin %q user %q, want args %q stdin %q as root", i, c.helperArgs(), c.stdin, c.h.User, w.args, w.stdin)
		}
	}
}

func TestBuildCopyRejects(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, line, want string }{
		{"parent directory", "COPY ../secret /x", "outside the build directory"},
		{"parent directory, hidden in the middle", "COPY sub/../../secret /x", "outside the build directory"},
		{"symlink leading outside", "COPY link /x", "escapes"},
		{"directory", "COPY sub /x", "only single files"},
		{"missing file", "COPY nope /x", "no such file"},
		{"chown without group", "COPY --chown=claude f /x", "give both user and group"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "f"), []byte("f"), 0o644)
			os.Mkdir(filepath.Join(dir, "sub"), 0o755)
			os.Symlink(outside, filepath.Join(dir, "link"))
			root, _ := os.OpenRoot(dir)
			defer root.Close()
			g := &fakeGuest{}
			b := &builder{guest: g, log: io.Discard, context: root}
			b.fromBase(&Base{})
			err := b.apply(parseString(t, "FROM x\n"+tt.line)[1])
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "line 2: COPY") {
				t.Errorf("got error %v, want one naming line 2 and containing %q", err, tt.want)
			}
			if len(g.sessions) != 0 {
				t.Errorf("a rejected COPY still ran %d sessions", len(g.sessions))
			}
		})
	}
}

func TestBuildEntrypointAndCmd(t *testing.T) {
	tests := []struct {
		name, dockerfile string
		entrypoint, cmd  []string
	}{
		{"ENTRYPOINT clears the base image's CMD", "FROM x\nENTRYPOINT [\"/e\"]", []string{"/e"}, nil},
		{"CMD after ENTRYPOINT is kept", "FROM x\nENTRYPOINT [\"/e\"]\nCMD [\"zsh\"]", []string{"/e"}, []string{"zsh"}},
		{"CMD before ENTRYPOINT is kept", "FROM x\nCMD [\"zsh\"]\nENTRYPOINT [\"/e\"]", []string{"/e"}, []string{"zsh"}},
		{"no ENTRYPOINT keeps the base CMD", "FROM x\nRUN true", nil, []string{"bash"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _, err := interpret(t, &Base{Cmd: []string{"bash"}}, tt.dockerfile, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(b.entrypoint, tt.entrypoint) || !slices.Equal(b.cmd, tt.cmd) {
				t.Errorf("entrypoint %q cmd %q, want %q %q", b.entrypoint, b.cmd, tt.entrypoint, tt.cmd)
			}
		})
	}
}

func TestBuildRunFailure(t *testing.T) {
	tests := []struct {
		name string
		fail func(proto.SessionHeader) (int, error)
		want string
	}{
		{"non-zero exit", func(h proto.SessionHeader) (int, error) { return 2, nil }, "line 3: RUN: exited with 2"},
		{"session refused", func(h proto.SessionHeader) (int, error) { return -1, fmt.Errorf(`user "x" not found`) }, `line 3: RUN: user "x" not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			root, _ := os.OpenRoot(dir)
			defer root.Close()
			g := &fakeGuest{fail: func(h proto.SessionHeader) (int, error) {
				if len(h.Argv) == 3 && h.Argv[2] == "false" {
					return tt.fail(h)
				}
				return 0, nil
			}}
			b := &builder{guest: g, log: io.Discard, context: root}
			b.fromBase(&Base{})
			var err error
			for _, in := range parseString(t, "FROM x\nRUN true\nRUN false\nRUN never")[1:] {
				if err = b.apply(in); err != nil {
					break
				}
			}
			if err == nil || err.Error() != tt.want {
				t.Errorf("got error %v, want %q", err, tt.want)
			}
			if last := g.sessions[len(g.sessions)-1]; last.script() != "false" {
				t.Errorf("the build went on after the failure, to %q", last.script())
			}
		})
	}
}

// The log gets the RUN output: the fake guest writes nothing, so check the
// session is handed the builder's log writer.
func TestBuildRunUsesLog(t *testing.T) {
	var log bytes.Buffer
	g := &logGuest{}
	root, _ := os.OpenRoot(t.TempDir())
	defer root.Close()
	b := &builder{guest: g, log: &log, context: root}
	b.fromBase(&Base{})
	if err := b.apply(parseString(t, "FROM x\nRUN echo hi")[1]); err != nil {
		t.Fatal(err)
	}
	if log.String() != "output of echo hi\n" {
		t.Errorf("log = %q", log.String())
	}
}

type logGuest struct{}

func (logGuest) Run(h proto.SessionHeader, _ io.Reader, out io.Writer) (int, error) {
	fmt.Fprintf(out, "output of %s\n", h.Argv[2])
	return 0, nil
}

// buildOpts writes a Dockerfile, a file to COPY and a fake agentd binary into
// a temporary directory, and returns Options for building it.
func buildOpts(t *testing.T, dockerfile string, log io.Writer) Options {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"Dockerfile": dockerfile, "f": "file body", "agentd": "AGENTD BINARY"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Options{
		Dockerfile: filepath.Join(dir, "Dockerfile"),
		Agentd:     filepath.Join(dir, "agentd"),
		HostUID:    501, HostGID: 20,
		Log: log,
		pull: func(_ context.Context, ref string) (*Base, io.ReadCloser, error) {
			if ref != "debian:bookworm-slim" {
				return nil, nil, fmt.Errorf("unexpected ref %s", ref)
			}
			return &Base{Digest: "sha256:abc", Env: []string{"PATH=/usr/bin:/bin"}, Cmd: []string{"bash"}}, io.NopCloser(strings.NewReader("ROOTFS TAR")), nil
		},
	}
}

// kind names a session by what it does, so a test can check the order.
func kind(s session) string {
	switch {
	case s.h.Argv[0] == "tar":
		return "extract"
	case len(s.h.Argv) == 3:
		return "RUN " + s.script()
	}
	sc := s.script()
	for _, k := range []struct{ name, script string }{
		{"setup", setupScript}, {"setup", setupScriptNoNIC}, {"mounts", mountScript}, {"cleanup", cleanupScript},
		{"align", alignScript}, {"agentd", agentdScript}, {"image.json", configScript}, {"exec", execScript},
	} {
		if sc == k.script {
			return k.name
		}
	}
	switch {
	case strings.Contains(sc, "cat >"):
		return "copy"
	case strings.Contains(sc, "mkdir -p \"$1\""):
		return "workdir"
	}
	return "unknown: " + sc
}

func TestBuildSequence(t *testing.T) {
	var log bytes.Buffer
	opts := buildOpts(t, `FROM debian:bookworm-slim
RUN useradd -m claude
USER claude
COPY --chown=claude:claude f /home/claude/f
WORKDIR /work
CMD ["zsh"]
`, &log)
	g := &fakeGuest{}
	if err := Build(context.Background(), g, opts); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, s := range g.sessions {
		got = append(got, kind(s))
	}
	want := []string{"setup", "extract", "mounts", "RUN useradd -m claude", "copy", "workdir", "align", "image.json", "agentd", "cleanup"}
	if !slices.Equal(got, want) {
		t.Fatalf("sessions:\n got  %q\n want %q", got, want)
	}

	byKind := map[string]session{}
	for _, s := range g.sessions {
		byKind[kind(s)] = s
	}
	// The builder VM's own steps run outside the image; everything else inside it.
	for k, s := range byKind {
		inVM := k == "setup" || k == "extract" || k == "mounts" || k == "cleanup"
		if inVM != (s.h.Root == "") {
			t.Errorf("%s: root %q", k, s.h.Root)
		}
	}
	if ex := byKind["extract"]; ex.stdin != "ROOTFS TAR" || !slices.Contains(ex.h.Argv, "--numeric-owner") {
		t.Errorf("extract: argv %q stdin %q", ex.h.Argv, ex.stdin)
	}
	if al := byKind["align"]; !slices.Equal(al.helperArgs(), []string{"claude", "501", "20"}) || al.h.User != "" {
		t.Errorf("align: args %q user %q, want claude 501 20 as root", al.helperArgs(), al.h.User)
	}
	if ag := byKind["agentd"]; ag.stdin != "AGENTD BINARY" {
		t.Errorf("agentd: stdin %q", ag.stdin)
	}

	var cfg proto.ImageConfig
	if err := json.Unmarshal([]byte(byKind["image.json"].stdin), &cfg); err != nil {
		t.Fatal(err)
	}
	dockerfile, _ := os.ReadFile(opts.Dockerfile)
	if cfg.User != "claude" || cfg.WorkingDir != "/work" || !slices.Equal(cfg.Cmd, []string{"zsh"}) || len(cfg.Entrypoint) != 0 ||
		!slices.Equal(cfg.Env, []string{"PATH=/usr/bin:/bin"}) || cfg.Base != "debian:bookworm-slim@sha256:abc" ||
		cfg.DockerfileSHA256 != fmt.Sprintf("%x", sha256.Sum256(dockerfile)) {
		t.Errorf("image.json = %+v", cfg)
	}
	if _, err := time.Parse(time.RFC3339, cfg.Built); err != nil {
		t.Errorf("built %q: %v", cfg.Built, err)
	}

	for _, want := range []string{"==> Preparing the disk and network", "==> Step 1/6: FROM debian:bookworm-slim", `==> Step 4/6: COPY [chown "claude:claude" chmod ""] f /home/claude/f`, "==> Finishing the image"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log.String())
		}
	}
}

func TestBuildSkipsAlignmentForRoot(t *testing.T) {
	g := &fakeGuest{}
	if err := Build(context.Background(), g, buildOpts(t, "FROM debian:bookworm-slim\nRUN true\n", io.Discard)); err != nil {
		t.Fatal(err)
	}
	for _, s := range g.sessions {
		if kind(s) == "align" {
			t.Error("aligned a build whose final user is root")
		}
	}
}

func TestBuildStopsAtFirstFailure(t *testing.T) {
	tests := []struct {
		name, failOn, want string
	}{
		{"setup", "setup", "prepare: exited with 1"},
		{"extract", "extract", "line 1: FROM: extract: tar exited with 1"},
		{"RUN", "RUN false", "line 2: RUN: exited with 1"},
		{"cleanup", "cleanup", "unmount: exited with 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &fakeGuest{}
			g.fail = func(h proto.SessionHeader) (int, error) {
				if kind(g.sessions[len(g.sessions)-1]) == tt.failOn {
					return 1, nil
				}
				return 0, nil
			}
			err := Build(context.Background(), g, buildOpts(t, "FROM debian:bookworm-slim\nRUN false\n", io.Discard))
			if err == nil || err.Error() != tt.want {
				t.Errorf("got error %v, want %q", err, tt.want)
			}
			if last := kind(g.sessions[len(g.sessions)-1]); last != tt.failOn {
				t.Errorf("the build went on after %s, to %s", tt.failOn, last)
			}
		})
	}
}

func TestBuildNetwork(t *testing.T) {
	const dockerfile = "FROM debian:bookworm-slim\nRUN true\n"
	run := func(t *testing.T, proxy []string, dockerfile string) (setup, runEnv []string, g *fakeGuest) {
		t.Helper()
		opts := buildOpts(t, dockerfile, io.Discard)
		opts.ProxyEnv = proxy
		g = &fakeGuest{}
		if err := Build(context.Background(), g, opts); err != nil {
			t.Fatal(err)
		}
		return []string{g.sessions[0].script()}, runs(g)[0].h.Env, g
	}
	t.Run("NAT card: DHCP, no proxy", func(t *testing.T) {
		setup, env, _ := run(t, nil, dockerfile)
		if setup[0] != setupScript || !strings.Contains(setup[0], "udhcpc") {
			t.Errorf("setup = %q", setup[0])
		}
		for _, e := range env {
			if strings.Contains(strings.ToLower(e), "proxy") {
				t.Errorf("RUN env has %q", e)
			}
		}
	})
	t.Run("proxy: no network card, proxy in RUN's env only", func(t *testing.T) {
		setup, env, g := run(t, proto.ProxyEnv(), dockerfile)
		if setup[0] != setupScriptNoNIC || strings.Contains(setup[0], "eth0") || strings.Contains(setup[0], "udhcpc") {
			t.Errorf("setup = %q", setup[0])
		}
		for _, want := range proto.ProxyEnv() {
			if !slices.Contains(env, want) {
				t.Errorf("RUN env lacks %q: %q", want, env)
			}
		}
		for _, s := range g.sessions {
			if kind(s) == "image.json" && strings.Contains(strings.ToLower(s.stdin), "proxy") {
				t.Errorf("image.json holds the builder's proxy: %s", s.stdin)
			}
		}
	})
	t.Run("the Dockerfile's own setting wins", func(t *testing.T) {
		_, env, _ := run(t, proto.ProxyEnv(), "FROM debian:bookworm-slim\nENV HTTPS_PROXY=http://corp:8080\nRUN true\n")
		var got []string
		for _, e := range env {
			if strings.HasPrefix(e, "HTTPS_PROXY=") {
				got = append(got, e)
			}
		}
		if !slices.Equal(got, []string{"HTTPS_PROXY=http://corp:8080"}) {
			t.Errorf("HTTPS_PROXY entries = %q", got)
		}
		if !slices.Contains(env, "https_proxy="+"http://"+proto.ProxyAddr) {
			t.Errorf("the other spelling should still be set: %q", env)
		}
	})
}

// kitDir writes a kit's files into a temporary folder.
func kitDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBuildKits(t *testing.T) {
	var log bytes.Buffer
	opts := buildOpts(t, `FROM debian:bookworm-slim
RUN useradd -m claude
ARG FLAVOR_ARG=kept
USER claude
WORKDIR /work
`, &log)
	opts.Kits = []Kit{
		{Name: "node", SHA256: "h1", Dir: kitDir(t, map[string]string{
			"Dockerfile": "ARG V=22\nENV NODE_HOME=/opt/node\nUSER nobody\nWORKDIR /opt\nRUN install $V\nCOPY n.sh /usr/local/bin/n.sh\n",
			"n.sh":       "NODE SCRIPT",
		})},
		{Name: "gh", SHA256: "h2", Dir: kitDir(t, map[string]string{"Dockerfile": "RUN echo gh\n"})},
		{Name: "hosts-only", SHA256: "h3", Dir: kitDir(t, nil)}, // no Dockerfile: no steps
	}
	g := &fakeGuest{}
	if err := Build(context.Background(), g, opts); err != nil {
		t.Fatal(err)
	}
	var got []string
	byKind := map[string]session{}
	for _, s := range g.sessions {
		got = append(got, kind(s))
		byKind[kind(s)] = s
	}
	want := []string{"setup", "extract", "mounts", "RUN useradd -m claude", "workdir", "workdir", "RUN install $V", "copy", "RUN echo gh", "align", "image.json", "agentd", "cleanup"}
	if !slices.Equal(got, want) {
		t.Fatalf("sessions:\n got  %q\n want %q", got, want)
	}
	// A kit starts as root, whatever the Dockerfile's USER; its own USER
	// and WORKDIR end with it.
	node, gh := byKind["RUN install $V"], byKind["RUN echo gh"]
	if node.h.User != "nobody" || node.h.Cwd != "/opt" || !slices.Contains(node.h.Env, "V=22") || slices.Contains(node.h.Env, "FLAVOR_ARG=kept") {
		t.Errorf("node's RUN: user %q cwd %q env %q", node.h.User, node.h.Cwd, node.h.Env)
	}
	if gh.h.User != "root" || gh.h.Cwd != "/work" || !slices.Contains(gh.h.Env, "NODE_HOME=/opt/node") || slices.Contains(gh.h.Env, "V=22") {
		t.Errorf("gh's RUN: user %q cwd %q env %q", gh.h.User, gh.h.Cwd, gh.h.Env)
	}
	if c := byKind["copy"]; c.stdin != "NODE SCRIPT" {
		t.Errorf("kit COPY read %q, want the kit's own n.sh", c.stdin)
	}
	if al := byKind["align"]; !slices.Equal(al.helperArgs(), []string{"claude", "501", "20"}) {
		t.Errorf("align: %q, want the Dockerfile's user", al.helperArgs())
	}
	var cfg proto.ImageConfig
	if err := json.Unmarshal([]byte(byKind["image.json"].stdin), &cfg); err != nil {
		t.Fatal(err)
	}
	wantKits := []proto.KitRef{{Name: "node", SHA256: "h1"}, {Name: "gh", SHA256: "h2"}, {Name: "hosts-only", SHA256: "h3"}}
	if cfg.User != "claude" || cfg.WorkingDir != "/work" || !slices.Contains(cfg.Env, "NODE_HOME=/opt/node") || !slices.Equal(cfg.Kits, wantKits) {
		t.Errorf("image.json = %+v", cfg)
	}
	for _, want := range []string{"==> Step 10/12: [node] RUN install $V", "==> Step 12/12: [gh] RUN echo gh"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log.String())
		}
	}
}

func TestBuildKitRejects(t *testing.T) {
	outside := kitDir(t, map[string]string{"secret": "S"})
	for name, df := range map[string]string{
		"FROM":        "FROM alpine\n",
		"ENTRYPOINT":  `ENTRYPOINT ["sh"]` + "\n",
		"CMD":         `CMD ["sh"]` + "\n",
		"COPY escape": "COPY ../" + filepath.Base(outside) + "/secret /x\n",
	} {
		t.Run(name, func(t *testing.T) {
			opts := buildOpts(t, "FROM debian:bookworm-slim\n", io.Discard)
			opts.Kits = []Kit{{Name: "bad", Dir: kitDir(t, map[string]string{"Dockerfile": df})}}
			g := &fakeGuest{}
			err := Build(context.Background(), g, opts)
			if err == nil || !strings.Contains(err.Error(), "kit bad") {
				t.Fatalf("err = %v", err)
			}
			if name != "COPY escape" && len(g.sessions) > 0 {
				t.Errorf("a bad fragment started the VM: %d sessions", len(g.sessions))
			}
		})
	}
}

func TestBuildKitUserStateAndStart(t *testing.T) {
	opts := buildOpts(t, `FROM debian:bookworm-slim
RUN useradd -m agent
USER agent
WORKDIR /work
`, io.Discard)
	opts.Kits = []Kit{
		{Name: "codex", SHA256: "h1", State: ".codex", Dir: kitDir(t, map[string]string{
			"Dockerfile": "USER ${KIT_USER}\nENV CODEX_HOME=${KIT_HOME}/.codex\nRUN install codex\n",
			"start.sh":   "echo codex start\n",
		})},
		{Name: "node", SHA256: "h2", Dir: kitDir(t, map[string]string{"Dockerfile": "RUN echo node\n"})},
		{Name: "mcp", SHA256: "h3", Dir: kitDir(t, map[string]string{"start.sh": "echo mcp start\n"})},
	}
	g := &fakeGuest{}
	if err := Build(context.Background(), g, opts); err != nil {
		t.Fatal(err)
	}
	var runs []session
	var execs []session
	var cfg proto.ImageConfig
	for _, s := range g.sessions {
		switch k := kind(s); {
		case strings.HasPrefix(k, "RUN "):
			runs = append(runs, s)
		case k == "exec":
			execs = append(execs, s)
		case k == "image.json":
			json.Unmarshal([]byte(s.stdin), &cfg)
		}
	}
	// KIT_USER and KIT_HOME are the Dockerfile's user; the kit installs as them.
	var install, mkdir session
	for _, r := range runs {
		switch r.script() {
		case "install codex":
			install = r
		case "mkdir -p '/home/agent/.codex'":
			mkdir = r
		}
	}
	if install.h.User != "agent" || !slices.Contains(install.h.Env, "CODEX_HOME=/home/agent/.codex") {
		t.Errorf("codex install: user %q env %q", install.h.User, install.h.Env)
	}
	// The state folder is made as the user, so its mount point is theirs.
	if mkdir.h.User != "agent" {
		t.Errorf("state folder: %+v (%d runs)", mkdir.h, len(runs))
	}
	// start.sh scripts are installed, and a runner goes in front of the entrypoint.
	var paths []string
	for _, e := range execs {
		paths = append(paths, e.helperArgs()...)
	}
	wantPaths := []string{KitsStartDir + "/codex/start.sh", KitsStartDir + "/mcp/start.sh", KitsStart}
	if !slices.Equal(paths, wantPaths) {
		t.Errorf("installed %q, want %q", paths, wantPaths)
	}
	if runner := execs[len(execs)-1].stdin; !strings.Contains(runner, "for k in codex mcp; do") || !strings.HasSuffix(runner, "exec \"$@\"\n") {
		t.Errorf("runner:\n%s", runner)
	}
	// No ENTRYPOINT: the runner, then the base's CMD.
	if !slices.Equal(cfg.Entrypoint, []string{KitsStart}) || !slices.Equal(cfg.Cmd, []string{"bash"}) {
		t.Errorf("entrypoint %q cmd %q", cfg.Entrypoint, cfg.Cmd)
	}
}

func TestBuildDefaultCmd(t *testing.T) {
	// A base with neither ENTRYPOINT nor CMD, and a Dockerfile that sets
	// neither: zsh, which run --shell starts.
	opts := buildOpts(t, "FROM scratchy\n", io.Discard)
	opts.pull = func(context.Context, string) (*Base, io.ReadCloser, error) {
		return &Base{Digest: "sha256:abc"}, io.NopCloser(strings.NewReader("ROOTFS TAR")), nil
	}
	g := &fakeGuest{}
	if err := Build(context.Background(), g, opts); err != nil {
		t.Fatal(err)
	}
	for _, s := range g.sessions {
		var cfg proto.ImageConfig
		if kind(s) == "image.json" && (json.Unmarshal([]byte(s.stdin), &cfg) != nil || !slices.Equal(cfg.Cmd, []string{"zsh"})) {
			t.Errorf("cmd %q", cfg.Cmd)
		}
	}
}

func TestBuildKitStartWrapsEntrypoint(t *testing.T) {
	opts := buildOpts(t, "FROM debian:bookworm-slim\nENTRYPOINT [\"/usr/local/bin/entrypoint.sh\"]\nCMD [\"zsh\"]\n", io.Discard)
	opts.Kits = []Kit{{Name: "mcp", Dir: kitDir(t, map[string]string{"start.sh": "true\n"})}}
	g := &fakeGuest{}
	if err := Build(context.Background(), g, opts); err != nil {
		t.Fatal(err)
	}
	var cfg proto.ImageConfig
	for _, s := range g.sessions {
		if kind(s) == "image.json" {
			json.Unmarshal([]byte(s.stdin), &cfg)
		}
	}
	if !slices.Equal(cfg.Entrypoint, []string{KitsStart, "/usr/local/bin/entrypoint.sh"}) || !slices.Equal(cfg.Cmd, []string{"zsh"}) {
		t.Errorf("entrypoint %q cmd %q", cfg.Entrypoint, cfg.Cmd)
	}
}
