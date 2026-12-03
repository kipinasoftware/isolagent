// Package testfs holds file system helpers for tests.
package testfs

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// errPrivilegeNotHeld is Windows' ERROR_PRIVILEGE_NOT_HELD: making a symlink
// needs an elevated process or Developer Mode there. No other OS returns it.
const errPrivilegeNotHeld = syscall.Errno(1314)

// Symlink makes link point at target. It skips the test where the OS refuses
// to make symlinks (Windows, neither elevated nor in Developer Mode), and fails
// it on any other error.
func Symlink(t testing.TB, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if errors.Is(err, errPrivilegeNotHeld) {
			t.Skipf("can't make symlinks here (on Windows: needs an elevated terminal or Developer Mode): %v", err)
		}
		t.Fatal(err)
	}
}
