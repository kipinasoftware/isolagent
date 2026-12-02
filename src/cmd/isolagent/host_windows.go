//go:build windows

package main

import (
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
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

// hostIDs: on Windows the host has no uids to match. Plan 9 shares keep the
// guest's owners themselves, so the flavor's user keeps its own (0: don't
// renumber it).
func hostIDs() (uid, gid int) { return 0, 0 }

// cloneSuffix ends a run's clone of an image: a differencing VHDX, which
// Windows recognizes by its extension.
const cloneSuffix = ".vhdx"

// upHandlesEnv tells the supervisor which inherited handles are up's pipes:
// progress, result and stop, as decimal handle values. Windows has no fds 3
// and 4 to pass them as.
const upHandlesEnv = "ISOLAGENT_UP_HANDLES"

// passPipes has the supervisor cmd start detached, inheriting up's progress
// and result pipes and a third one, stop, which is how up asks it to stop:
// a process without a console gets no signal Go can send. Writing a byte
// asks; up closing its end (exiting) doesn't. cleanup, after cmd.Start,
// closes the child's end.
func passPipes(cmd *exec.Cmd, progress, result *os.File) (stop func() error, cleanup func(), err error) {
	stopR, stopW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	var hs []syscall.Handle
	var ids []string
	for _, f := range []*os.File{progress, result, stopR} {
		h := windows.Handle(f.Fd())
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			stopR.Close()
			stopW.Close()
			return nil, nil, err
		}
		hs = append(hs, syscall.Handle(h))
		ids = append(ids, strconv.FormatUint(uint64(h), 10))
	}
	attr := detachAttr()
	attr.AdditionalInheritedHandles = hs
	cmd.SysProcAttr = attr
	cmd.Env = append(os.Environ(), upHandlesEnv+"="+strings.Join(ids, ","))
	// stopW stays open as long as up runs; the OS closes it when up exits.
	return func() error { _, err := stopW.Write([]byte{1}); return err }, func() { stopR.Close() }, nil
}

// upPipes are the pipes passPipes gave this supervisor. A stop request on
// the third is passed on to sigs as SIGTERM.
func upPipes(sigs chan<- os.Signal) (progress, result *os.File, ok bool) {
	ids := strings.Split(os.Getenv(upHandlesEnv), ",")
	os.Unsetenv(upHandlesEnv)
	if len(ids) != 3 {
		return nil, nil, false
	}
	var files [3]*os.File
	for i, id := range ids {
		n, err := strconv.ParseUint(id, 10, 64)
		h := windows.Handle(n)
		if t, terr := windows.GetFileType(h); err != nil || terr != nil || t != windows.FILE_TYPE_PIPE {
			return nil, nil, false
		}
		// Not for the processes this one starts: the VM's worker would hold
		// up's pipes open.
		_ = windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0)
		files[i] = os.NewFile(uintptr(h), []string{"up-progress", "up-report", "up-stop"}[i])
	}
	go func() {
		b := make([]byte, 1)
		if n, _ := files[2].Read(b); n > 0 {
			sigs <- syscall.SIGTERM
		}
	}()
	return files[0], files[1], true
}

// kernelAsset is the default kernel, under the install (repo) root: one
// with Hyper-V's drivers (scripts/build-kernel-hyperv.sh).
const kernelAsset = "assets/kernel-hyperv/vmlinux"
