//go:build windows

package instance

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// tryLockFile takes an exclusive lock on f without waiting. held is true
// when another process has it.
func tryLockFile(f *os.File) (held bool, err error) {
	var ol windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true, nil
	}
	return false, err
}

func unlockFile(f *os.File) {
	var ol windows.Overlapped
	windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
}

// socketDir holds the supervisors' sockets: in the user's own temp folder
// (%LOCALAPPDATA%\Temp), which its ACL already keeps from other users.
func socketDir() string { return filepath.Join(os.TempDir(), "isolagent") }

// ownedByMe: what's in the user's temp folder is the user's.
func ownedByMe(fs.FileInfo) bool { return true }

// privateDir: the user's temp folder is private by its ACL; Windows has no
// mode bits to check.
func privateDir(fi fs.FileInfo) bool { return fi.Mode()&fs.ModeSymlink == 0 }

// alive reports whether a process exists and hasn't exited (access denied:
// it exists, it's just not ours).
func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}
