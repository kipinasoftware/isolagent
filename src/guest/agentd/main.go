//go:build linux

// agentd is the in-guest agent. It runs as PID 1 from the initramfs, sets up
// the minimal filesystems, connects to the host over vsock and serves
// requests until told to power off.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/mdlayher/vsock"
	"golang.org/x/sys/unix"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "open-url" { // not the agent: the command that asks the host to open a link
		os.Exit(openURL(os.Args[2:], os.Stderr))
	}
	// UTC, like the host's supervisor.log, so the two logs line up.
	log.SetFlags(log.LstdFlags | log.Lmicroseconds | log.LUTC | log.Lmsgprefix)
	log.SetPrefix("agentd: ")
	if os.Getpid() == 1 {
		setupInit()
		startReaper()
	}

	// Listen before sending Hello: the host opens sessions only after Hello, so
	// the listener is guaranteed to be up by then.
	ln, err := vsock.Listen(proto.SessionPort, nil)
	if err != nil {
		fatal(err)
	}
	go acceptFromHost(ln, "session", func(c net.Conn) { serveSession(c) })
	// Published ports (isolagent ports): the host connects here for each client of a Mac port.
	if pub, err := vsock.Listen(proto.PublishPort, nil); err != nil {
		log.Printf("publish listener: %v", err)
	} else {
		go acceptFromHost(pub, "publish", servePublished)
	}

	// The egress proxy for programs in the guest (HTTP_PROXY): each connection
	// goes to the host's gate, the only way out.
	if pl, err := net.Listen("tcp", proto.ProxyAddr); err != nil {
		log.Printf("proxy listener: %v", err)
	} else {
		go serveForward(pl, proto.HeaderProxy, dialGuestPort)
	}
	// The same for containers (see docker.go), without credential injection:
	// they don't trust isolagent's CA.
	if pl, err := net.Listen("tcp", proto.ContainerProxyAddr); err != nil {
		log.Printf("container proxy listener: %v", err)
	} else {
		go serveForward(pl, proto.HeaderProxyPlain, dialGuestPort)
	}
	// The credential endpoint (GCE_METADATA_HOST); the host answers only when it has credentials to give.
	if cl, err := net.Listen("tcp", proto.CredsAddr); err != nil {
		log.Printf("creds listener: %v", err)
	} else {
		go serveForward(cl, proto.HeaderCreds, dialGuestPort)
	}

	// Links for the host's browser (BROWSER, xdg-open); the host decides which it opens.
	if ul, err := net.Listen("tcp", proto.OpenURLAddr); err != nil {
		log.Printf("open-url listener: %v", err)
	} else {
		go serveForward(ul, proto.HeaderOpenURL, dialGuestPort)
	}

	conn, err := dialHost()
	if err != nil {
		fatal(err)
	}
	enc := json.NewEncoder(conn)
	if err := enc.Encode(proto.Hello{Uptime: uptime(), Kernel: kernelRelease(), Features: []string{proto.FeatureStderr, proto.FeatureOpenURL}}); err != nil {
		fatal(err)
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var req proto.Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			fatal(err)
		}
		resp := handle(req)
		if err := enc.Encode(resp); err != nil {
			fatal(err)
		}
		if req.Op == "poweroff" {
			poweroff()
		}
	}
	fatal(errors.Join(errors.New("host connection closed"), sc.Err()))
}

func handle(req proto.Request) proto.Response {
	resp := proto.Response{ID: req.ID}
	switch req.Op {
	case "tunnels": // argv: Mac ports to make reachable as 127.0.0.1:<port> (and proxy:<port>)
		if err := openTunnels(req.Argv, dialGuestPort); err != nil {
			resp.Exit, resp.Error = -1, err.Error()
		}
	case "clock": // argv: the host's time in Unix nanoseconds
		if len(req.Argv) != 1 {
			resp.Exit, resp.Error = -1, "clock needs one value"
			break
		}
		before := time.Now()
		if changed, err := syncClock(req.Argv[0]); err != nil {
			resp.Exit, resp.Error = -1, err.Error()
		} else if changed {
			n, _ := strconv.ParseInt(req.Argv[0], 10, 64) // syncClock checked it
			resp.Output = fmt.Sprintf("clock was %v off: set", time.Unix(0, n).Sub(before).Round(time.Millisecond))
			log.Print(resp.Output)
		}
	case "docker": // start rootless Docker if the image has it; Output: env lines for sessions
		env, err := startDocker()
		if err != nil {
			resp.Exit, resp.Error = -1, err.Error()
		}
		resp.Output = strings.Join(env, "\n")
	case "stats": // Output: proto.Stats as JSON, for isolagent top
		s, err := readStats()
		if err != nil {
			resp.Exit, resp.Error = -1, err.Error()
			break
		}
		out, _ := json.Marshal(s)
		resp.Output = string(out)
	case "procs": // Output: proto.Procs as JSON, for isolagent top
		p, err := readProcs()
		if err != nil {
			resp.Exit, resp.Error = -1, err.Error()
			break
		}
		out, _ := json.Marshal(p)
		resp.Output = string(out)
	case "ping", "poweroff":
	case "exec":
		if len(req.Argv) == 0 {
			resp.Exit, resp.Error = -1, "empty argv"
			break
		}
		cmd := exec.Command(req.Argv[0], req.Argv[1:]...)
		cmd.Dir = "/root"
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := startTracked(cmd, cmd.Start)
		if err == nil {
			err = waitTracked(cmd)
		}
		resp.Output = out.String()
		var ee *exec.ExitError
		switch {
		case errors.As(err, &ee):
			resp.Exit = ee.ExitCode()
		case err != nil:
			resp.Exit, resp.Error = -1, err.Error()
		}
	default:
		resp.Exit, resp.Error = -1, "unknown op "+req.Op
	}
	return resp
}

func dialGuestPort() (net.Conn, error) { return vsock.Dial(vsock.Host, proto.GuestPort, nil) }

// acceptFromHost serves connections on a vsock listener, refusing any that
// don't come from the host (see fromHost).
func acceptFromHost(ln net.Listener, what string, serve func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("%s listener: %v", what, err)
			return
		}
		if !fromHost(c.RemoteAddr()) {
			log.Printf("%s: rejected connection from %v, not the host", what, c.RemoteAddr())
			c.Close()
			continue
		}
		go serve(c)
	}
}

// dialHost retries briefly: the vsock transport can come up a moment after init starts.
func dialHost() (*vsock.Conn, error) {
	var err error
	for range 500 {
		var c *vsock.Conn
		if c, err = vsock.Dial(vsock.Host, proto.HostPort, nil); err == nil {
			return c, nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil, err
}

func setupInit() {
	mounts := []struct{ src, dst, fstype string }{
		{"proc", "/proc", "proc"},
		{"sysfs", "/sys", "sysfs"},
		{"devtmpfs", "/dev", "devtmpfs"},
		{"devpts", "/dev/pts", "devpts"},
		{"tmpfs", "/dev/shm", "tmpfs"},
		{"cgroup2", "/sys/fs/cgroup", "cgroup2"},
		{"tmpfs", "/tmp", "tmpfs"},
		{"tmpfs", "/run", "tmpfs"},
	}
	for _, m := range mounts {
		_ = os.MkdirAll(m.dst, 0o755)
		if err := unix.Mount(m.src, m.dst, m.fstype, 0, ""); err != nil && !errors.Is(err, unix.EBUSY) {
			log.Printf("mount %s: %v", m.dst, err)
		}
	}
	// What udev and systemd would do, for rootless containers (startDocker):
	// /dev/net/tun and /dev/fuse usable by everyone, and mount events under /
	// propagating into the user's mount namespaces.
	_ = os.Chmod("/dev/net/tun", 0o666)
	_ = os.Chmod("/dev/fuse", 0o666)
	_ = unix.Mount("", "/", "", unix.MS_REC|unix.MS_SHARED, "")
	if err := loopbackUp(); err != nil {
		log.Printf("loopback: %v", err)
	}
	_ = unix.Sethostname([]byte("sandbox"))
	os.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	os.Setenv("HOME", "/root")
}

func uptime() float64 {
	b, _ := os.ReadFile("/proc/uptime")
	f, _ := strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	return f
}

func kernelRelease() string {
	var u unix.Utsname
	_ = unix.Uname(&u)
	return unix.ByteSliceToString(u.Release[:])
}

func poweroff() {
	if os.Getpid() == 1 {
		stopAll(stopGrace)
	}
	unix.Sync()
	_ = unix.Reboot(unix.LINUX_REBOOT_CMD_POWER_OFF)
	select {}
}

// stopGrace is how long poweroff waits for processes to exit. The host
// waits 10s for the VM to stop (shutdownTimeout in internal/vm).
const stopGrace = 5 * time.Second

// stopAll asks every process to exit and waits up to grace for them, so a
// program writing to a shared folder (Cursor's settings database) finishes
// instead of being cut off mid-write. SIGTERM first; after a second, SIGHUP
// for what's left: interactive shells ignore SIGTERM and exit when their
// terminal hangs up. Sent together, SIGHUP would kill a program before its
// SIGTERM handler ran.
func stopAll(grace time.Duration) {
	_ = unix.Kill(-1, unix.SIGTERM)
	waitExit(min(time.Second, grace))
	_ = unix.Kill(-1, unix.SIGHUP)
	waitExit(grace - min(time.Second, grace))
}

// waitExit waits up to d for every process but agentd to exit.
func waitExit(d time.Duration) {
	for end := time.Now().Add(d); liveProcs("/proc", os.Getpid()) > 0 && time.Now().Before(end); {
		time.Sleep(100 * time.Millisecond)
	}
}

// fatal powers the VM off when running as init, since PID 1 exiting panics the kernel.
func fatal(err error) {
	log.Print(err)
	if os.Getpid() == 1 {
		poweroff()
	}
	os.Exit(1)
}
