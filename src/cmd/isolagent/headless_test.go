package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/image"
	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// fakeAgentd plays agentd for sessions without a tty, as a cat that also
// reports on stderr: it answers the Open frame as an agentd with
// FeatureStderr does, echoes Stdin frames as Stdout, and at the end of input
// writes the byte count to stderr and exits with 7. opened gets each header.
// With old set it's an agentd from before FrameStderr: no answer to the Open
// frame, everything on stdout.
func fakeAgentd(opened chan<- proto.SessionHeader, old bool) func() (net.Conn, error) {
	return func() (net.Conn, error) {
		host, vmSide := net.Pipe()
		go func() {
			defer vmSide.Close()
			_, p, err := proto.ReadFrame(vmSide)
			if err != nil {
				return
			}
			var h proto.SessionHeader
			json.Unmarshal(p, &h)
			if opened != nil {
				opened <- h
			}
			if !old {
				proto.WriteFrame(vmSide, proto.FrameStderr, nil)
			}
			n := 0
			for {
				typ, p, err := proto.ReadFrame(vmSide)
				if err != nil {
					return
				}
				if typ == proto.FrameStdin && len(p) == 0 {
					if !old {
						proto.WriteFrame(vmSide, proto.FrameStderr, []byte("bytes: "+strings.Repeat("#", n%7)))
					}
					proto.WriteFrame(vmSide, proto.FrameExit, proto.EncodeExit(7, ""))
					return
				}
				n += len(p)
				proto.WriteFrame(vmSide, proto.FrameStdout, p)
			}
		}()
		return host, nil
	}
}

// headlessControl serves ct on a temporary socket and returns its path.
func headlessControl(t *testing.T, ct *control) string {
	t.Helper()
	// Not t.TempDir(): a test's name can make that path too long for a socket.
	dir, err := os.MkdirTemp("", "ia-")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); os.RemoveAll(dir) })
	if ct.pub == nil {
		ct.pub = newPublisher(fakeGuest, nil)
	}
	if ct.down == nil {
		ct.down = func() {}
	}
	go ct.serve(ln)
	return sock
}

// pipeSession runs relayPipes through the supervisor at sock, as exec --no-tty does.
func pipeSession(sock string, h proto.SessionHeader, stdin io.Reader) (stdout, stderr []byte, code int, msg string, err error) {
	conn, err := joinDial(sock)()
	if err != nil {
		return nil, nil, 0, "", err
	}
	defer conn.Close()
	var out, errOut bytes.Buffer
	code, msg, err = relayPipes(conn, h, stdin, &out, &errOut)
	return out.Bytes(), errOut.Bytes(), code, msg, err
}

func TestRelayPipes(t *testing.T) {
	opened := make(chan proto.SessionHeader, 1)
	sock := headlessControl(t, &control{dial: fakeAgentd(opened, false), features: []string{proto.FeatureStderr}})
	out, errOut, code, msg, err := pipeSession(sock, proto.SessionHeader{Argv: []string{"cat"}, TTY: true}, strings.NewReader("hello\x00\xff\n"))
	if err != nil || msg != "" || code != 7 {
		t.Fatalf("exit (%d, %q, %v), want 7", code, msg, err)
	}
	if string(out) != "hello\x00\xff\n" {
		t.Errorf("stdout %q: want the input, byte for byte", out)
	}
	if string(errOut) != "bytes: #" { // 8 bytes in
		t.Errorf("stderr %q", errOut)
	}
	if h := <-opened; h.TTY || !h.SeparateStderr {
		t.Errorf("header %+v: want pipes and stderr apart", h)
	}
}

// Several long sessions at once through one supervisor, each with megabytes
// of binary data in both directions: every one gets its own bytes back.
func TestParallelPipeSessions(t *testing.T) {
	sock := headlessControl(t, &control{dial: fakeAgentd(nil, false), features: []string{proto.FeatureStderr}})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload := make([]byte, 4<<20+i*8191)
			rand.Read(payload)
			out, errOut, code, _, err := pipeSession(sock, proto.SessionHeader{Argv: []string{"cat"}}, bytes.NewReader(payload))
			if err != nil || code != 7 {
				t.Errorf("session %d: exit %d, %v", i, code, err)
			}
			if !bytes.Equal(out, payload) {
				t.Errorf("session %d: got %d bytes back of %d, or other bytes", i, len(out), len(payload))
			}
			if !bytes.HasPrefix(errOut, []byte("bytes: ")) {
				t.Errorf("session %d: stderr %q", i, errOut)
			}
		}()
	}
	wg.Wait()
}

// An image with an agentd from before FrameStderr: refused with what to do,
// by the supervisor that knows its features, and by the client when the
// supervisor is older too. Never a merged stream passed off as stdout.
func TestOldAgentdIsRefused(t *testing.T) {
	opened := make(chan proto.SessionHeader, 1)
	sock := headlessControl(t, &control{dial: fakeAgentd(opened, true)})
	out, _, _, msg, err := pipeSession(sock, proto.SessionHeader{Argv: []string{"cat"}}, strings.NewReader("x"))
	if err != nil || !strings.Contains(msg, "rebuild the image") || len(out) != 0 {
		t.Errorf("supervisor: out %q, msg %q, %v", out, msg, err)
	}
	select {
	case h := <-opened:
		t.Errorf("the command was started anyway: %+v", h)
	default:
	}

	host, vmSide := fakeAgentd(nil, true)()
	_ = vmSide
	var stdout bytes.Buffer
	_, _, err = relayPipes(host, proto.SessionHeader{Argv: []string{"cat"}}, strings.NewReader("x"), &stdout, io.Discard)
	if !errors.Is(err, errOldAgentd) || stdout.Len() != 0 {
		t.Errorf("client: stdout %q, %v", stdout.String(), err)
	}
}

func TestSessionEnvAndCwd(t *testing.T) {
	opened := make(chan proto.SessionHeader, 1)
	ct := &control{dial: fakeAgentd(opened, false), features: []string{proto.FeatureStderr},
		env: []string{"HTTPS_PROXY=http://127.0.0.1:3128", "DOCKER_HOST=unix:///run/user/1000/docker.sock"}, cwd: "/Users/me/proj"}
	sock := headlessControl(t, ct)

	_, _, _, msg, err := pipeSession(sock, proto.SessionHeader{Argv: []string{"x"}, ExtraEnv: []string{"PORT=41000", "DOCKER_HOST=tcp://elsewhere"}}, strings.NewReader(""))
	if err != nil || !strings.Contains(msg, "DOCKER_HOST") {
		t.Errorf("an env the supervisor sets: msg %q, %v", msg, err)
	}
	select {
	case <-opened:
		t.Error("the refused session reached the VM")
	default:
	}

	if _, _, code, msg, err := pipeSession(sock, proto.SessionHeader{Argv: []string{"x"}, ExtraEnv: []string{"PORT=41000"}}, strings.NewReader("")); err != nil || msg != "" || code != 7 {
		t.Fatalf("exit (%d, %q, %v)", code, msg, err)
	}
	h := <-opened
	if want := []string{"HTTPS_PROXY=http://127.0.0.1:3128", "DOCKER_HOST=unix:///run/user/1000/docker.sock", "PORT=41000"}; !slices.Equal(h.ExtraEnv, want) {
		t.Errorf("extra env %q, want the supervisor's, then the caller's", h.ExtraEnv)
	}
	if h.Cwd != "/Users/me/proj" {
		t.Errorf("cwd %q: want the sandbox's default", h.Cwd)
	}
	pipeSession(sock, proto.SessionHeader{Argv: []string{"x"}, Cwd: "/tmp"}, strings.NewReader(""))
	if h := <-opened; h.Cwd != "/tmp" {
		t.Errorf("cwd %q: want the caller's", h.Cwd)
	}
}

// A client that goes away takes the VM's side of its session with it, even
// when the command never prints: that's what makes agentd hang it up.
func TestClientGoneClosesTheSession(t *testing.T) {
	vmClosed := make(chan struct{})
	dial := func() (net.Conn, error) {
		host, vmSide := net.Pipe()
		go func() {
			defer close(vmClosed)
			for {
				if _, _, err := proto.ReadFrame(vmSide); err != nil {
					return
				}
			}
		}()
		return host, nil
	}
	ct := &control{dial: dial}
	sock := headlessControl(t, ct)
	c, err := joinDial(sock)()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := json.Marshal(proto.SessionHeader{Argv: []string{"sleep", "1000"}})
	proto.WriteFrame(c, proto.FrameOpen, h)
	waitFor(t, "the session to be counted", func() bool { return ct.status().Sessions == 1 })
	c.Close()
	select {
	case <-vmClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("the VM's side stayed open after the client left")
	}
	waitFor(t, "the session to be counted out", func() bool { return ct.status().Sessions == 0 })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestIdleTimeout(t *testing.T) {
	downs := make(chan struct{}, 4)
	ct := &control{dial: fakeAgentd(nil, false), features: []string{proto.FeatureStderr}, idle: 150 * time.Millisecond, down: func() { downs <- struct{}{} }}
	sock := headlessControl(t, ct)
	ct.watchIdle()

	// An open session holds the sandbox for longer than the timeout.
	stdinR, stdinW := io.Pipe()
	done := make(chan struct{})
	go func() { pipeSession(sock, proto.SessionHeader{Argv: []string{"cat"}}, stdinR); close(done) }()
	waitFor(t, "the session", func() bool { return ct.status().Sessions == 1 })
	select {
	case <-downs:
		t.Fatal("stopped with a session open")
	case <-time.After(400 * time.Millisecond):
	}
	stdinW.Close()
	<-done
	select {
	case <-downs:
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped after the last session closed")
	}
	st, err := requestStatus(sock, time.Second)
	if err != nil || !st.Stopping || st.Sessions != 0 {
		t.Errorf("status %+v, %v: want stopping", st, err)
	}
	ct.stop()
	select {
	case <-downs:
		t.Error("stopped twice")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestStatusAndUnpublish(t *testing.T) {
	sock := headlessControl(t, &control{dial: fakeAgentd(nil, false)})
	a, b := freePort(t), freePort(t)
	list, err := requestPorts(sock, []string{portSpec(a, 3000), portSpec(b, 3001)})
	if err != nil || len(list) != 2 {
		t.Fatalf("publish: %q %v", list, err)
	}
	st, err := requestStatus(sock, time.Second)
	if err != nil || !slices.Contains(st.Ports, portPair{a, 3000}) || !slices.Contains(st.Ports, portPair{b, 3001}) || st.Sessions != 0 {
		t.Fatalf("status %+v, %v", st, err)
	}
	list, err = requestPorts(sock, nil, portSpec(a, 0))
	if err != nil || len(list) != 1 || !strings.Contains(list[0], portSpec(b, 0)) {
		t.Errorf("after --rm: %q %v", list, err)
	}
	if ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", portSpec(a, 0))); err != nil {
		t.Errorf("the port is still taken: %v", err)
	} else {
		ln.Close()
	}
	if _, err := requestPorts(sock, nil, portSpec(a, 0)); err == nil || !strings.Contains(err.Error(), "isn't published") {
		t.Errorf("removing it again: %v", err)
	}
}

// portSpec is "host:guest", or just the host port when guest is 0.
func portSpec(host, guest int) string {
	if guest == 0 {
		return strconv.Itoa(host)
	}
	return strconv.Itoa(host) + ":" + strconv.Itoa(guest)
}

// A supervisor from before status answers by closing: it's serving, so ready.
func TestStatusFromOldSupervisor(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ia-")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			io.ReadAll(io.LimitReader(c, 16))
			c.Close()
		}
	}()
	if _, err := requestStatus(sock, time.Second); !errors.Is(err, errOldSupervisor) {
		t.Errorf("got %v", err)
	}
}

func TestExpandPublish(t *testing.T) {
	got, err := expandPublish("41000-41002")
	if err != nil || !slices.Equal(got, []portPair{{41000, 41000}, {41001, 41001}, {41002, 41002}}) {
		t.Errorf("%v %v", got, err)
	}
	got, err = expandPublish("8000-8001:3000-3001")
	if err != nil || !slices.Equal(got, []portPair{{8000, 3000}, {8001, 3001}}) {
		t.Errorf("%v %v", got, err)
	}
	if got, err := expandPublish("8080:3000"); err != nil || !slices.Equal(got, []portPair{{8080, 3000}}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"41002-41000", "8000-8009:3000", "8000-8009:3000-3001", "0-5", "1-70000", "a-b", "1-5000"} {
		if _, err := expandPublish(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestExecArguments(t *testing.T) {
	before, cmd, found := cutCommand([]string{"--name", "x", "--no-tty", "--", "claude", "--", "-p"})
	if !found || !slices.Equal(before, []string{"--name", "x", "--no-tty"}) || !slices.Equal(cmd, []string{"claude", "--", "-p"}) {
		t.Errorf("%q %q %v", before, cmd, found)
	}
	if before, cmd, found := cutCommand([]string{"dir"}); found || len(cmd) != 0 || !slices.Equal(before, []string{"dir"}) {
		t.Errorf("no command: %q %q %v", before, cmd, found)
	}
	for _, args := range [][]string{{"--no-tty", "dir", "--cwd", "/x"}, {"dir", "--no-tty", "--cwd", "/x"}, {"--no-tty", "--cwd", "/x", "dir"}} {
		fs := flag.NewFlagSet("exec", flag.ContinueOnError)
		noTTY, cwd := fs.Bool("no-tty", false, ""), fs.String("cwd", "", "")
		target, ok := parseAround(fs, args)
		if !ok || !slices.Equal(target, []string{"dir"}) || !*noTTY || *cwd != "/x" {
			t.Errorf("%q: target %q, ok %v, no-tty %v, cwd %q", args, target, ok, *noTTY, *cwd)
		}
	}
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	if _, ok := parseAround(fs, []string{"a", "b"}); ok {
		t.Error("two targets accepted")
	}
	var e envFlags
	if err := e.Set("PORT=41000"); err != nil || e.Set("EMPTY=") != nil || !slices.Equal(e, []string{"PORT=41000", "EMPTY="}) {
		t.Errorf("%q %v", e, err)
	}
	for _, bad := range []string{"PORT", "=x", "A B=c", "1X=y"} {
		if e.Set(bad) == nil {
			t.Errorf("--env %q accepted", bad)
		}
	}
}

// A sandbox with a name of its own is found by the folder it was started for.
func TestResolveRunningNamed(t *testing.T) {
	home := t.TempDir()
	repo, other := filepath.Join(home, "repo"), filepath.Join(home, "other")
	os.MkdirAll(repo, 0o755)
	os.MkdirAll(other, 0o755)
	es := []instance.Entry{
		{Name: "steffe-repo", Running: true, Info: instance.Info{Workdir: repo, Flavor: claudeFlavor.Name}},
		{Name: "steffe-other", Running: true, Info: instance.Info{Workdir: other, Flavor: claudeFlavor.Name}},
	}
	pick := func(args []string, cwd string, es []instance.Entry) (string, error) {
		e, err := resolveRunning(args, []flavor.Flavor{claudeFlavor}, cwd, home, es)
		return e.Name, err
	}
	if n, err := pick(nil, repo, es); n != "steffe-repo" || err != nil {
		t.Errorf("from its dir: %q %v", n, err)
	}
	if n, err := pick([]string{other}, home, es); n != "steffe-other" || err != nil {
		t.Errorf("by dir: %q %v", n, err)
	}
	if n, err := pick([]string{"steffe-other"}, repo, es); n != "steffe-other" || err != nil {
		t.Errorf("by name: %q %v", n, err)
	}
	two := append(es, instance.Entry{Name: "steffe-repo-2", Running: true, Info: instance.Info{Workdir: repo, Flavor: claudeFlavor.Name}})
	if _, err := pick(nil, repo, two); err == nil {
		t.Error("two sandboxes for one folder: picked one")
	}
}

func TestPsEntries(t *testing.T) {
	started := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	entries := []instance.Entry{
		{Name: "steffe-repo", Running: true, Info: instance.Info{Flavor: "claude-sandbox", Workdir: "/Users/me/repo", GuestWorkdir: "/Users/me/repo", PID: 7, Started: started, CPUs: 8, MemoryMiB: 16384,
			Shares: []instance.ShareInfo{{Host: "/Users/me/repo", Guest: "/Users/me/repo"}}}},
		{Name: "claude-sandbox-old", Running: true, Info: instance.Info{Flavor: "claude-sandbox", Workdir: "/Users/me/old", PID: 8}},
		{Name: "claude-sandbox-stopped"},
	}
	got := psEntries(entries, func(name string) (controlStatus, error) {
		if name == "claude-sandbox-old" {
			return controlStatus{}, errOldSupervisor
		}
		return controlStatus{Sessions: 3, Ports: []portPair{{41000, 3000}}}, nil
	})
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	b, _ := json.Marshal(got)
	for _, want := range []string{`"name":"steffe-repo"`, `"flavor":"claude-sandbox"`, `"workdir":"/Users/me/repo"`, `"pid":7`, `"cpus":8`, `"memory_mib":16384`, `"started":"2026-11-20T09:00:00Z"`,
		`"shares":[{"host":"/Users/me/repo","guest":"/Users/me/repo","read_only":false}]`, `"ports":[{"host":41000,"guest":3000}]`, `"sessions":3`,
		`"name":"claude-sandbox-old","flavor":"claude-sandbox","workdir":"/Users/me/old","shares":[],"pid":8`, `"ports":[],"sessions":null`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("ps --json lacks %s:\n%s", want, b)
		}
	}
	if b, _ := json.Marshal(psEntries(nil, nil)); string(b) != "[]" {
		t.Errorf("nothing running: %s", b)
	}
}

// Without a terminal to ask on, an unapproved project file comes back as
// what to review; isolagent approve's record of that content approves it for
// any sandbox, and an answer given on a terminal for this one still counts.
func TestApproverWithoutPrompt(t *testing.T) {
	instDir, shared := t.TempDir(), filepath.Join(t.TempDir(), "approved")
	a := approver{out: io.Discard, shared: shared}
	v1 := &config.Settings{Raw: []byte("allow = [\"example.com\"]\n")}

	ok, err := a.project(v1, nil, "/Users/me/proj", instDir)
	var need *approvalNeeded
	if ok || !errors.As(err, &need) {
		t.Fatalf("unapproved: %v %v", ok, err)
	}
	if need.File != filepath.FromSlash("/Users/me/proj/.isolagent.toml") || need.Hash != projectHash(v1, nil) || !slices.Equal(need.Diff, []string{`+allow = ["example.com"]`}) {
		t.Errorf("request %+v", need)
	}
	if !strings.Contains(err.Error(), "isolagent approve --hash "+need.Hash+" "+filepath.FromSlash("/Users/me/proj")) {
		t.Errorf("error %q doesn't say how to approve", err)
	}

	if err := recordApproval(shared, need.Hash, v1.Raw); err != nil {
		t.Fatal(err)
	}
	if ok, err := a.project(v1, nil, "/Users/me/proj", instDir); !ok || err != nil {
		t.Fatalf("approved by hash: %v %v", ok, err)
	}
	// Another sandbox with the same file: not asked again.
	if ok, err := a.project(v1, nil, "/Users/me/worktree-2", t.TempDir()); !ok || err != nil {
		t.Errorf("the same content in another folder: %v %v", ok, err)
	}

	// A change is shown against what was approved for this sandbox.
	v2 := &config.Settings{Raw: []byte("allow = [\"example.com\", \"evil.example\"]\n")}
	ok, err = a.project(v2, nil, "/Users/me/proj", instDir)
	if ok || !errors.As(err, &need) || !slices.Equal(need.Diff, []string{`-allow = ["example.com"]`, `+allow = ["example.com", "evil.example"]`}) {
		t.Errorf("changed: %v %v %+v", ok, err, need)
	}

	// Approved on a terminal for this sandbox only.
	other := t.TempDir()
	if ok, err := approveProject(v2, nil, "/Users/me/proj", other, strings.NewReader("y\n"), io.Discard); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := a.project(v2, nil, "/Users/me/proj", other); !ok || err != nil {
		t.Errorf("approved on the terminal: %v %v", ok, err)
	}
	if ok, _ := a.project(v2, nil, "/Users/me/proj", t.TempDir()); ok {
		t.Error("a terminal approval counted for another sandbox")
	}
}

func TestApproverFlavorDiff(t *testing.T) {
	instDir := t.TempDir()
	snap := filepath.Join(t.TempDir(), "claude-dev")
	os.MkdirAll(snap, 0o755)
	os.WriteFile(filepath.Join(snap, "Dockerfile"), []byte("FROM debian\n"), 0o644)
	p := &config.Settings{Raw: []byte("flavor = \".isolagent/claude-dev\"\n")}
	pf := &projectFlavorSnap{src: "/p/.isolagent/claude-dev", digest: "d1", files: []string{"Dockerfile"}, dir: snap, approvedDir: filepath.Join(instDir, "flavor")}
	_, err := approver{out: io.Discard}.project(p, pf, "/p", instDir)
	var need *approvalNeeded
	if !errors.As(err, &need) || need.Flavor != pf.src || !slices.Equal(need.FlavorDiff, []string{"new: Dockerfile", "+FROM debian"}) {
		t.Errorf("%v %+v", err, need)
	}
	if need.Hash == projectHash(p, nil) {
		t.Error("the flavor isn't part of the hash")
	}
}

func TestEnsureImageWithoutPrompt(t *testing.T) {
	img := filepath.Join(t.TempDir(), "claude-dev-1234.ext4")
	var need *imageNeeded
	if err := ensureImage(img, "/snap", "d1", nil, io.Discard); !errors.As(err, &need) || need.Stale || need.Image != img {
		t.Errorf("missing: %v", err)
	}
	os.WriteFile(img, nil, 0o644)
	os.WriteFile(img+".flavor", []byte("d0\n"), 0o644)
	if err := ensureImage(img, "/snap", "d1", nil, io.Discard); !errors.As(err, &need) || !need.Stale {
		t.Errorf("stale: %v", err)
	}
	os.WriteFile(img+".flavor", []byte("d1\n"), 0o644)
	if err := ensureImage(img, "/snap", "d1", nil, io.Discard); err != nil {
		t.Errorf("up to date: %v", err)
	}
}

// The supervisor's report carries what the caller needs, and the exit code
// says which kind of failure it was.
func TestUpReport(t *testing.T) {
	report := func(err error) (int, upReport, string) {
		logR, logW, _ := os.Pipe()
		resR, resW, _ := os.Pipe()
		u := &upMode{out: &reportWriter{f: logW}, result: resW}
		code := u.fail(err)
		u.fail(errors.New("a second failure isn't reported"))
		line, _ := io.ReadAll(resR)
		progress, _ := io.ReadAll(logR)
		var r upReport
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("report %q: %v", line, err)
		}
		return code, r, string(progress)
	}
	if code, r, _ := report(errors.New("boom")); code != 1 || r.Code != 1 || r.Failure.Error != "boom" || r.Failure.Approval != nil || r.Failure.Image != nil {
		t.Errorf("plain error: %d %+v", code, r)
	}
	if code, r, _ := report(&approvalNeeded{File: "/p/.isolagent.toml", Hash: "abc", Diff: []string{"+x"}}); code != exitNeedsApproval || r.Failure.Approval == nil || r.Failure.Approval.Hash != "abc" {
		t.Errorf("approval: %d %+v", code, r)
	}
	if code, r, _ := report(&imageNeeded{Image: "/i.ext4", Flavor: "/f"}); code != exitNeedsImage || r.Failure.Image == nil || r.Failure.Image.Image != "/i.ext4" {
		t.Errorf("image: %d %+v", code, r)
	}
}

func TestReviewAndFlavorEntries(t *testing.T) {
	home, images := t.TempDir(), t.TempDir()
	env := hostEnv{home: home, configDir: t.TempDir(), cfg: cfgFor(home)}
	// Two flavors in flavors_dir (the home here): one built and current, one never built.
	for _, n := range []string{"claude-sandbox", "opencode-sandbox", "notes"} {
		os.MkdirAll(filepath.Join(home, n), 0o755)
		os.WriteFile(filepath.Join(home, n, "Dockerfile"), []byte("FROM debian\n"), 0o644)
	}
	os.WriteFile(filepath.Join(images, "claude-sandbox"+diskExt), nil, 0o644)
	proj := filepath.Join(home, "proj")
	os.MkdirAll(filepath.Join(proj, ".isolagent/claude-dev"), 0o755)
	os.WriteFile(filepath.Join(proj, ".isolagent/claude-dev/Dockerfile"), []byte("FROM debian\n"), 0o644)

	got, err := flavorEntries([]string{proj}, env, images)
	if err != nil || len(got) != 2 {
		t.Fatalf("no project file: %+v %v", got, err)
	}
	if c := got[0]; c.Name != "claude-sandbox" || c.Agent != "claude" || !c.ImageBuilt || c.ImageStale || c.ModelAccess != "subscription" || c.Project {
		t.Errorf("claude-sandbox: %+v", c)
	}
	if o := got[1]; o.Name != "opencode-sandbox" || o.Agent != "opencode" || o.ImageBuilt || o.ImageStale {
		t.Errorf("opencode-sandbox: %+v", o)
	}
	// The size a start gets: config.toml's, or the flavor's own where it says.
	os.WriteFile(filepath.Join(home, "opencode-sandbox", config.FlavorFile), []byte("memory_mib = 16384\n"), 0o644)
	got, _ = flavorEntries([]string{proj}, env, images)
	if c, o := got[0], got[1]; c.CPUs != env.cfg.CPUs || c.MemoryMiB != env.cfg.MemoryMiB || o.CPUs != env.cfg.CPUs || o.MemoryMiB != 16384 {
		t.Errorf("sizes: %d/%d and %d/%d, config %d/%d", c.CPUs, c.MemoryMiB, o.CPUs, o.MemoryMiB, env.cfg.CPUs, env.cfg.MemoryMiB)
	}
	// A settings file that can't be read has no size a start would get.
	os.WriteFile(filepath.Join(home, "opencode-sandbox", config.FlavorFile), []byte("cpus = 0\n"), 0o644)
	if got, _ = flavorEntries([]string{proj}, env, images); got[1].CPUs != 0 || got[1].MemoryMiB != 0 || got[1].ModelAccess != "" {
		t.Errorf("unreadable settings: %+v", got[1])
	}
	os.WriteFile(filepath.Join(home, "opencode-sandbox", config.FlavorFile), []byte("memory_mib = 16384\n"), 0o644)
	// The Dockerfile changes after the build: stale. The settings file doesn't count.
	later := time.Now().Add(time.Hour)
	os.WriteFile(filepath.Join(home, "claude-sandbox", config.FlavorFile), []byte("allow = []\n"), 0o644)
	os.Chtimes(filepath.Join(home, "claude-sandbox", config.FlavorFile), later, later)
	if got, _ := flavorEntries([]string{proj}, env, images); got[0].ImageStale {
		t.Error("a settings change made the image stale")
	}
	os.Chtimes(filepath.Join(home, "claude-sandbox", "Dockerfile"), later, later)
	if got, _ := flavorEntries([]string{proj}, env, images); !got[0].ImageStale {
		t.Error("a newer Dockerfile didn't make the image stale")
	}

	// The project's own flavor, with its image by digest.
	os.WriteFile(filepath.Join(proj, config.ProjectFile), []byte("flavor = \".isolagent/claude-dev\"\n"), 0o644)
	r, err := reviewProject([]string{proj}, env)
	if err != nil || r.flavor == nil || r.snap == nil || r.snap.digest == "" {
		t.Fatalf("review: %+v %v", r, err)
	}
	defer r.cleanup()
	if projectHash(r.settings, r.snap) == projectHash(r.settings, nil) {
		t.Error("the flavor isn't in the hash")
	}
	got, err = flavorEntries([]string{proj}, env, images)
	if err != nil || len(got) != 3 || !got[2].Project || got[2].Name != "claude-dev" || got[2].ImageBuilt {
		t.Fatalf("with a project flavor: %+v %v", got, err)
	}
	os.WriteFile(got[2].Image, nil, 0o644)
	os.WriteFile(got[2].Image+".flavor", []byte(r.snap.digest+"\n"), 0o644)
	if got, _ := flavorEntries([]string{proj}, env, images); !got[2].ImageBuilt || got[2].ImageStale {
		t.Errorf("built from this content: %+v", got[2])
	}
	os.WriteFile(filepath.Join(proj, ".isolagent/claude-dev/Dockerfile"), []byte("FROM debian:13\n"), 0o644)
	if got, _ := flavorEntries([]string{proj}, env, images); !got[2].ImageStale {
		t.Errorf("flavor changed since the build: %+v", got[2])
	}

	// build --project asks nothing: unapproved content is what to approve.
	var need *approvalNeeded
	if err := buildProject([]string{proj}, "", env, "k", "i", "a", image.VMConfig{}); !errors.As(err, &need) || need.Flavor == "" {
		t.Errorf("build --project, unapproved: %v", err)
	}
	// Approved at the prompt of a sandbox started with --name: that one's approval counts.
	named := instance.Dir(env.configDir, "mine")
	os.MkdirAll(named, 0o700)
	os.WriteFile(filepath.Join(named, "project-approved"), []byte(need.Hash+"\n"), 0o600)
	if err := buildProject([]string{proj}, "mine", env, "k", "i", "a", image.VMConfig{}); err == nil || errors.As(err, &need) {
		t.Errorf("build --project --name mine, approved there: %v, want the build itself to fail", err)
	}
	// A project's flavor that sizes the VM is refused at start, so it lists no size.
	os.WriteFile(filepath.Join(proj, ".isolagent/claude-dev", config.FlavorFile), []byte("memory_mib = 60000\n"), 0o644)
	if got, _ := flavorEntries([]string{proj}, env, images); got[2].CPUs != 0 || got[2].MemoryMiB != 0 {
		t.Errorf("project flavor with a size: %+v", got[2])
	}
}

// exec --no-tty's own failures, usage errors included, exit 125, never a code
// the command could have returned.
func TestExecNoTTYUsageErrorsExit125(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(config.Path(home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(home), []byte("flavors_dir = \"~\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--no-tty", "--cwd", "rel", "--", "true"},
		{"--no-tty", "--bogus", "--", "true"},
		{"--no-tty", "a", "b", "--", "true"},
		{"--no-tty"},
	} {
		if code := execShell(args); code != exitOwnFailure {
			t.Errorf("%q: exit %d, want %d", args, code, exitOwnFailure)
		}
	}
	if code := execShell([]string{"--cwd", "rel", "--", "true"}); code != 2 {
		t.Errorf("without --no-tty: exit %d, want 2", code)
	}
}
