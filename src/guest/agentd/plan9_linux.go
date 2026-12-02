package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// plan9Msize is the largest 9P message, and the socket buffer size: what
// Windows' Plan 9 server is used with (hcsshim's guest agent does the same).
const plan9Msize = 65536

// mount9p mounts the host's Plan 9 share named tag at target. On Windows
// that's how host folders reach the guest: Hyper-V serves them over a
// Hyper-V socket, and the kernel's 9p client speaks over a socket handed to
// it as a file descriptor (trans=fd), which mount(8) can't do. A read-only
// share is refused by the host's server; readOnly also mounts it read-only.
func mount9p(tag, target string, readOnly bool) error {
	if tag == "" || strings.ContainsAny(tag, ",= ") {
		return fmt.Errorf("share name %q: must be non-empty, without commas, = or spaces", tag)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	fd, err := dialPlan9()
	if err != nil {
		return fmt.Errorf("connect to the host's Plan 9 server: %w", err)
	}
	// The mount holds its own reference to the socket.
	defer unix.Close(fd)
	for _, opt := range []int{unix.SO_RCVBUF, unix.SO_SNDBUF} {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, opt, plan9Msize); err != nil {
			return err
		}
	}
	var flags uintptr
	if readOnly {
		flags |= unix.MS_RDONLY
	}
	data := fmt.Sprintf("trans=fd,rfdno=%d,wfdno=%d,msize=%d,aname=%s", fd, fd, plan9Msize, tag)
	if err := unix.Mount(tag, target, "9p", flags, data); err != nil {
		return fmt.Errorf("mount: %w", err)
	}
	return nil
}

// dialPlan9 connects a vsock socket to proto.Plan9Port on the host. Connects
// that time out are retried, as hcsshim's guest agent does.
func dialPlan9() (int, error) {
	var err error
	for range 10 {
		var fd int
		fd, err = unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			return -1, err
		}
		err = unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_HOST, Port: proto.Plan9Port})
		if err == nil {
			return fd, nil
		}
		unix.Close(fd)
		if !errors.Is(err, unix.ETIMEDOUT) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return -1, err
}
