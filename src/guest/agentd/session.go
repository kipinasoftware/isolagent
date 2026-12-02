//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/mdlayher/vsock"
	"golang.org/x/sys/unix"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

const (
	// drainTimeout bounds how long output is still forwarded after the process
	// exits. Without it, a background job holding the terminal open would keep
	// the session alive. Under a pty it's counted from the exit; with pipes,
	// from the last output (see pumpOutput).
	drainTimeout = 100 * time.Millisecond
	// drainCap bounds the pipe drain as a whole: a background job writing more
	// often than drainTimeout would otherwise keep the session open forever.
	drainCap = 2 * time.Second
	// hangupGrace is how long a process gets to exit after SIGHUP before SIGKILL.
	hangupGrace = 2 * time.Second
)

// serveSession runs one session on conn (see proto.SessionPort): an Open
// frame starts the process, then input and output flow as frames until the
// process exits. The last frame is always Exit, unless the host is gone.
func serveSession(conn io.ReadWriteCloser) {
	defer conn.Close()
	code, err := runSession(conn)
	msg := ""
	if err != nil {
		msg = err.Error()
		log.Printf("session: %v", err) // on the console, next to the kernel's own messages
	}
	_ = proto.WriteFrame(conn, proto.FrameExit, proto.EncodeExit(code, msg))
}

// fromHost reports whether a session connection comes from the host. Sessions
// start processes as root, and a process inside the guest could otherwise reach
// agentd's port itself over vsock loopback and get a root shell.
func fromHost(a net.Addr) bool {
	va, ok := a.(*vsock.Addr)
	return ok && va.ContextID == vsock.Host
}

// proc is a started session process and its end of the terminal: a pty, or
// plain pipes when the session has no TTY.
type proc struct {
	cmd     *exec.Cmd
	out     *os.File                      // the process's output; reads honour deadlines
	errOut  *os.File                      // its stderr, when the session keeps it apart; else nil
	tty     bool                          // out is a pty
	in      io.Writer                     // the process's input
	closeIn func() error                  // end of input
	resize  func(rows, cols uint16) error // change the window size
	close   func()                        // release our ends once the session is over
}

func runSession(conn io.ReadWriter) (code int, err error) {
	t, payload, err := proto.ReadFrame(conn)
	if err != nil {
		return -1, fmt.Errorf("read open frame: %w", err)
	}
	if t != proto.FrameOpen {
		return -1, fmt.Errorf("first frame is type %d, want open", t)
	}
	var h proto.SessionHeader
	if err := json.Unmarshal(payload, &h); err != nil {
		return -1, fmt.Errorf("bad session header: %w", err)
	}
	if h, err = imageDefaults(h); err != nil {
		return -1, err
	}
	cmd, err := sessionCommand(h)
	if err != nil {
		return -1, err
	}
	start := startPipes
	if h.TTY {
		start = startTTY
	}
	if h.SeparateStderr {
		if h.TTY {
			return -1, errors.New("a session with a tty has one output: stderr can't be kept apart")
		}
		// The host's proof that this agentd keeps the streams apart, before
		// the process can have printed anything.
		if err := proto.WriteFrame(conn, proto.FrameStderr, nil); err != nil {
			return -1, err
		}
	}
	p, err := start(cmd, h)
	if err != nil {
		return -1, err
	}
	defer p.close()
	pid, started := cmd.Process.Pid, time.Now()
	log.Printf("session %d: started %q, user %q, tty %v", pid, h.Argv, h.User, h.TTY)
	defer func() {
		log.Printf("session %d: ended after %v, code %d", pid, time.Since(started).Round(time.Millisecond), code)
	}()

	var exited atomic.Bool
	outs := []*os.File{p.out}
	outDone := make(chan struct{}, 2)
	go func() { pumpOutput(conn, p.out, proto.FrameStdout, &exited, p.tty); outDone <- struct{}{} }()
	if p.errOut != nil {
		outs = append(outs, p.errOut)
		go func() { pumpOutput(conn, p.errOut, proto.FrameStderr, &exited, false); outDone <- struct{}{} }()
	}
	// Buffered so these goroutines never block once nobody is listening. The
	// input pump ends when serveSession closes conn.
	inDone := make(chan error, 1)
	go func() { inDone <- pumpInput(conn, p) }()
	waitDone := make(chan error, 1)
	go func() { waitDone <- waitTracked(cmd) }()

	select {
	case err := <-waitDone:
		exited.Store(true)
		for _, f := range outs {
			if err := f.SetReadDeadline(time.Now().Add(drainTimeout)); err != nil {
				log.Printf("session: output drain deadline: %v", err)
			}
		}
		for range outs {
			<-outDone
		}
		return exitCode(err)
	case err := <-inDone:
		// The host went away (or broke protocol): hang up, like closing a terminal window.
		hangup(cmd.Process.Pid, waitDone)
		return -1, fmt.Errorf("session input: %w", err)
	}
}

// pumpOutput forwards what the process writes to f as frames of type typ,
// until f ends or its read deadline passes: runSession sets one when the
// process exits, so a background job holding f open can't keep the session
// alive. With pipes the deadline is moved on before each read once the
// process has exited: what it wrote is all sent, however long the host takes
// to read it, and the session ends once nothing has come for drainTimeout,
// or drainCap after the exit was first seen, whichever comes first.
// (A deadline that passed while a frame waited for the host would otherwise
// drop the rest of a large output.) A pty keeps the fixed deadline: a
// background job printing to the terminal must not hold the session.
func pumpOutput(conn io.Writer, f *os.File, typ proto.FrameType, exited *atomic.Bool, tty bool) {
	buf := make([]byte, 32*1024)
	var last time.Time
	for {
		if !tty && exited.Load() {
			if last.IsZero() {
				last = time.Now().Add(drainCap)
			}
			d := time.Now().Add(drainTimeout)
			if d.After(last) {
				d = last
			}
			_ = f.SetReadDeadline(d)
		}
		n, err := f.Read(buf)
		if n > 0 && proto.WriteFrame(conn, typ, buf[:n]) != nil {
			return
		}
		if err != nil {
			return
		}
	}
}

// sessionCommand builds the command from the header: argv, the user (looked
// up in the chroot's own /etc/passwd), chroot, working directory and env.
func sessionCommand(h proto.SessionHeader) (*exec.Cmd, error) {
	if len(h.Argv) == 0 {
		return nil, errors.New("empty argv")
	}
	cmd := &exec.Cmd{Path: h.Argv[0], Args: h.Argv}
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: h.Root}
	home := "/root"
	if h.User != "" {
		root := h.Root
		if root == "" {
			root = "/"
		}
		a, err := lookupUser(root, h.User)
		if err != nil {
			return nil, err
		}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: a.uid, Gid: a.gid, Groups: a.groups}
		home = a.home
	}
	// With a chroot, Go changes into Dir after entering the new root, so Dir is a path inside it.
	cmd.Dir = h.Cwd
	if cmd.Dir == "" {
		cmd.Dir = home
	}
	cmd.Env = h.Env
	if len(cmd.Env) == 0 {
		cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "HOME=") })
		if h.TTY {
			cmd.Env = append(cmd.Env, "TERM=xterm-256color")
		}
	}
	for _, kv := range h.ExtraEnv {
		k, _, _ := strings.Cut(kv, "=")
		cmd.Env = slices.DeleteFunc(cmd.Env, func(e string) bool { return strings.HasPrefix(e, k+"=") })
		cmd.Env = append(cmd.Env, kv)
	}
	// A bare name is looked up in the session's own PATH, inside the chroot if
	// there is one. exec.Command would use agentd's PATH, which lacks e.g.
	// ~/.local/bin, where the image keeps claude.
	if !strings.Contains(cmd.Path, "/") {
		path, err := lookPath(cmd.Path, cmd.Env, h.Root)
		if err != nil {
			return nil, err
		}
		cmd.Path = path
	}
	// Docker sets HOME from the user's passwd entry unless the env already has it.
	if !slices.ContainsFunc(cmd.Env, func(e string) bool { return strings.HasPrefix(e, "HOME=") }) {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	return cmd, nil
}

// lookPath finds name in the PATH of env, checking files under root (the
// chroot, or / when empty), and returns its path as seen inside root.
func lookPath(name string, env []string, root string) (string, error) {
	pathVar := ""
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			pathVar = v
		}
	}
	for _, dir := range filepath.SplitList(pathVar) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue // a relative PATH entry would depend on the working directory
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(filepath.Join(root, p)); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("exec: %q: not found in PATH %s", name, pathVar)
}

// startTTY starts cmd under a new pty sized from h.
func startTTY(cmd *exec.Cmd, h proto.SessionHeader) (*proc, error) {
	var ptmx *os.File
	err := startTracked(cmd, func() (err error) {
		ptmx, err = pty.StartWithSize(cmd, &pty.Winsize{Rows: h.Rows, Cols: h.Cols})
		return err
	})
	if err != nil {
		return nil, err
	}
	if ptmx, err = nonblocking(ptmx); err != nil {
		_ = cmd.Process.Kill()
		_ = waitTracked(cmd)
		return nil, err
	}
	return &proc{
		cmd:     cmd,
		out:     ptmx,
		tty:     true,
		in:      ptmx,
		closeIn: func() error { return nil }, // a terminal has no end of input; Ctrl-D is just a byte
		resize:  func(rows, cols uint16) error { return setsize(ptmx, rows, cols) },
		close:   func() { ptmx.Close() },
	}, nil
}

// startPipes starts cmd with plain pipes: stdin, and stdout and stderr merged
// into one output, as in a docker build log, or each on its own pipe when the
// header asks (SeparateStderr). The process gets its own process group, so
// hangup reaches its children too.
func startPipes(cmd *exec.Cmd, h proto.SessionHeader) (*proc, error) {
	var files []*os.File // every pipe end, closed on failure
	pipe := func() (r, w *os.File, err error) {
		if r, w, err = os.Pipe(); err == nil {
			files = append(files, r, w)
		}
		return r, w, err
	}
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
	}
	inR, inW, err := pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := pipe()
	if err != nil {
		closeAll()
		return nil, err
	}
	var errR *os.File
	errW := outW
	if h.SeparateStderr {
		if errR, errW, err = pipe(); err != nil {
			closeAll()
			return nil, err
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	cmd.SysProcAttr.Setpgid = true
	err = startTracked(cmd, cmd.Start)
	if err != nil {
		closeAll()
		return nil, err
	}
	inR.Close() // the child has its own copies now
	outW.Close()
	if errR != nil {
		errW.Close()
	}
	// The process may stop reading before the host stops sending (it closed
	// its stdin, or it's exiting): the rest of the input is dropped, and the
	// session still ends with the process's own exit code.
	return &proc{
		cmd:     cmd,
		out:     outR,
		errOut:  errR,
		in:      &discardAfterError{w: inW},
		closeIn: func() error { inW.Close(); return nil }, // a second end of input is nothing new
		resize:  func(uint16, uint16) error { return errors.New("resize needs a session with a tty") },
		close: func() {
			inW.Close()
			outR.Close()
			if errR != nil {
				errR.Close()
			}
		},
	}, nil
}

// discardAfterError writes to w until a write fails, then accepts and drops
// everything.
type discardAfterError struct {
	w      io.Writer
	failed bool
}

func (d *discardAfterError) Write(p []byte) (int, error) {
	if !d.failed {
		if _, err := d.w.Write(p); err != nil {
			d.failed = true
		}
	}
	return len(p), nil
}

// pumpInput feeds Stdin frames to the process, with an empty one meaning end
// of input, and applies Resize frames, until the connection ends or an
// unexpected frame arrives.
func pumpInput(conn io.Reader, p *proc) error {
	for {
		t, payload, err := proto.ReadFrame(conn)
		if err != nil {
			return err
		}
		switch t {
		case proto.FrameStdin:
			if len(payload) == 0 {
				if err := p.closeIn(); err != nil {
					return err
				}
				continue
			}
			if _, err := p.in.Write(payload); err != nil {
				return err
			}
		case proto.FrameResize:
			rows, cols, err := proto.DecodeResize(payload)
			if err != nil {
				return err
			}
			if err := p.resize(rows, cols); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected frame type %d", t)
		}
	}
}

// nonblocking replaces f with a non-blocking duplicate. creack/pty calls
// f.Fd(), which switches the file to blocking mode, where Go silently ignores
// read deadlines (so the output drain would wait forever on Linux). A
// non-blocking file goes through Go's poller, where deadlines work.
func nonblocking(f *os.File) (*os.File, error) {
	fd, err := unix.Dup(int(f.Fd()))
	f.Close()
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}

// setsize resizes the pty without pty.Setsize, which would call f.Fd() and
// make the file blocking again (see nonblocking).
func setsize(f *os.File, rows, cols uint16) error {
	sc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	err = sc.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	})
	return errors.Join(err, ioctlErr)
}

// hangup sends SIGHUP to the session's process group, then SIGKILL if it is
// still running after hangupGrace. Both start functions make the process lead
// its own process group, so its pid is also the group id.
func hangup(pid int, waitDone <-chan error) {
	_ = syscall.Kill(-pid, syscall.SIGHUP)
	select {
	case <-waitDone:
	case <-time.After(hangupGrace):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-waitDone
	}
}

// exitCode reports a signal death as 128+signal, like a shell does: Ctrl-C gives 130.
func exitCode(err error) (int, error) {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}
