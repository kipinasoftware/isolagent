//go:build windows

package main

import (
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// sigWinch is the terminal-resized signal: Windows has none, so this one
// never arrives. (A console reports resizes as input events instead.)
var sigWinch os.Signal = noSignal{}

type noSignal struct{}

func (noSignal) String() string { return "no signal" }
func (noSignal) Signal()        {}

// openNoFollow opens path for reading without following a symlink: a
// reparse point is opened itself, and the caller's check for a regular file
// turns it away.
func openNoFollow(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// detachAttr starts the supervisor without the console, so closing the
// terminal doesn't end it.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}

func isPipe(fd int) bool {
	t, err := windows.GetFileType(windows.Handle(fd))
	return err == nil && t == windows.FILE_TYPE_PIPE
}

// hostIDs: on Windows the host has no uids to match. Plan 9 shares keep the
// guest's owners themselves, so the flavor's user keeps its own (0: don't
// renumber it).
func hostIDs() (uid, gid int) { return 0, 0 }

// cloneSuffix ends a run's clone of an image: a differencing VHDX, which
// Windows recognizes by its extension.
const cloneSuffix = ".vhdx"
