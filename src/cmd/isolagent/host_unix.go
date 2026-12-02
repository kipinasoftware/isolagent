//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// sigWinch is the terminal-resized signal.
var sigWinch os.Signal = syscall.SIGWINCH

// openNoFollow opens path for reading without following a symlink or
// blocking on a FIFO.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- callers check what they opened
}

// detachAttr starts the supervisor in a session of its own, so the
// terminal's hangup doesn't reach it.
func detachAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func isPipe(fd int) bool {
	var st syscall.Stat_t
	return syscall.Fstat(fd, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFIFO
}

// hostIDs are the user's uid and gid, which a flavor's user is renumbered to
// so that files it writes to a share are the user's on the host.
func hostIDs() (uid, gid int) { return os.Getuid(), os.Getgid() }

// cloneSuffix ends a run's clone of an image (see cloneImage).
const cloneSuffix = ""

// passPipes has the supervisor cmd start detached, with up's progress and
// result pipes as its fds 3 and 4 (see upPipes). stop asks it to stop as
// soon as its start is over; cleanup, after cmd.Start, closes what up no
// longer needs.
func passPipes(cmd *exec.Cmd, progress, result *os.File) (stop func() error, cleanup func(), err error) {
	cmd.ExtraFiles = []*os.File{progress, result}
	cmd.SysProcAttr = detachAttr()
	return func() error { return cmd.Process.Signal(syscall.SIGTERM) }, func() {}, nil
}

// upPipes are the pipes passPipes gave this supervisor. A stop comes as
// SIGTERM, which the caller already listens for.
func upPipes(chan<- os.Signal) (progress, result *os.File, ok bool) {
	// os.NewFile never returns nil for these, so check they're up's pipes.
	if !isPipe(3) || !isPipe(4) {
		return nil, nil, false
	}
	// Not for the processes this one starts: the VMM would hold up's pipes open.
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	return os.NewFile(3, "up-progress"), os.NewFile(4, "up-report"), true
}

// kernelAsset is the default kernel, under the install (repo) root.
const kernelAsset = "assets/vmlinux"
