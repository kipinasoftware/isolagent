//go:build windows

package vm

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"github.com/Microsoft/go-winio/vhd"
	"golang.org/x/sys/windows"
)

var procGetVirtualDiskInformation = windows.NewLazySystemDLL("virtdisk.dll").NewProc("GetVirtualDiskInformation")

// diskChain is path and, if it's a differencing VHDX, its parents up to the
// base disk. A VM needs access to every file in the chain.
func diskChain(path string) ([]string, error) {
	chain := []string{path}
	for len(chain) < 16 {
		parent, err := vhdxParent(chain[len(chain)-1])
		if err != nil {
			return nil, err
		}
		if parent == "" {
			return chain, nil
		}
		chain = append(chain, parent)
	}
	return nil, fmt.Errorf("%s: more than %d disks in its chain", path, len(chain))
}

// vhdxParent is the parent of a differencing VHDX, or "" for any other disk.
func vhdxParent(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	x, err := isVHDX(f)
	f.Close()
	if err != nil || !x {
		return "", err
	}
	// Version 2 parameters take no access mask: GetInfoOnly says it instead.
	params := vhd.OpenVirtualDiskParameters{Version: 2, Version2: vhd.OpenVersion2{GetInfoOnly: true}}
	h, err := vhd.OpenVirtualDiskWithParameters(path, vhd.VirtualDiskAccessNone, vhd.OpenVirtualDiskFlagNoParents, &params)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	defer syscall.CloseHandle(h)

	// GET_VIRTUAL_DISK_INFO with Version GET_VIRTUAL_DISK_INFO_PARENT_LOCATION:
	// the version (4 bytes), then, in a union aligned to 8, ParentResolved
	// (a BOOL) and the parent's path as a NUL-terminated wide string.
	const parentLocation = 3
	buf := make([]byte, 64*1024)
	*(*uint32)(unsafe.Pointer(&buf[0])) = parentLocation
	size := uint32(len(buf))
	r, _, _ := procGetVirtualDiskInformation.Call(uintptr(h), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buf[0])), 0)
	switch syscall.Errno(r) {
	case 0:
	case windows.ERROR_VHD_INVALID_TYPE: // not a differencing disk
		return "", nil
	default:
		return "", fmt.Errorf("%s: GetVirtualDiskInformation: %w", path, syscall.Errno(r))
	}
	if *(*uint32)(unsafe.Pointer(&buf[8])) == 0 {
		return "", fmt.Errorf("%s: its parent disk can't be found", path)
	}
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(&buf[12]))), nil
}
