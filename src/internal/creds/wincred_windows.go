//go:build windows

package creds

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32     = windows.NewLazySystemDLL("advapi32.dll")
	procCredRead = advapi32.NewProc("CredReadW")
	procCredFree = advapi32.NewProc("CredFree")
)

// credential is Win32's CREDENTIALW.
type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

const credTypeGeneric = 1

// readWinCred reads the generic credential named target from the Windows
// Credential Manager and returns its password.
func readWinCred(target string) (string, error) {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return "", err
	}
	var c *credential
	if r, _, err := procCredRead.Call(uintptr(unsafe.Pointer(t)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&c))); r == 0 {
		if errors.Is(err, windows.ERROR_NOT_FOUND) {
			return "", fmt.Errorf("no generic credential %s in the Credential Manager", target)
		}
		return "", fmt.Errorf("read credential %s: %w", target, err)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(c))) //nolint:errcheck // CredFree returns nothing
	blob := unsafe.Slice(c.CredentialBlob, c.CredentialBlobSize)
	return credText(blob), nil
}
