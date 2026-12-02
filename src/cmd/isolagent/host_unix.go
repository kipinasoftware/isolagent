//go:build unix

package main

import (
	"os"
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
