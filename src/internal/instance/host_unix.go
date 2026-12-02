//go:build unix

package instance

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// tryLockFile takes an exclusive lock on f without waiting. held is true
// when another process has it.
func tryLockFile(f *os.File) (held bool, err error) {
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func unlockFile(f *os.File) { unix.Flock(int(f.Fd()), unix.LOCK_UN) }

// socketDir holds the supervisors' sockets: short, for the socket path limit.
func socketDir() string { return fmt.Sprintf("/tmp/isolagent-%d", os.Getuid()) }

// ownedByMe reports whether fi (from Lstat) belongs to this user.
func ownedByMe(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t) // os.FileInfo carries the standard library's type, not x/sys's
	return ok && int(st.Uid) == os.Getuid()
}

// privateDir reports whether the directory fi (from Lstat) in the shared
// /tmp is ours and closed to others.
func privateDir(fi fs.FileInfo) bool { return ownedByMe(fi) && fi.Mode().Perm() == 0o700 }

// alive reports whether a process exists (EPERM: it does, it's just not ours).
func alive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// longPath is path: only Windows has short names.
func longPath(path string) string { return path }
