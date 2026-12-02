package instance

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLongPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), "A Long Folder Name")
	if err := os.Mkdir(long, 0o755); err != nil {
		t.Fatal(err)
	}
	long, _ = filepath.EvalSymlinks(long) // the temp dir itself can be short (ADMINI~1)
	buf := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetShortPathName(windows.StringToUTF16Ptr(long), &buf[0], uint32(len(buf)))
	short := windows.UTF16ToString(buf[:n])
	if err != nil || short == long {
		t.Skipf("no 8.3 names on this volume (%q, %v)", short, err)
	}
	for in, want := range map[string]string{
		short:                                long,
		filepath.Join(short, "not", "there"): filepath.Join(long, "not", "there"),
		long:                                 long,
	} {
		if got := longPath(in); got != want {
			t.Errorf("longPath(%q) = %q, want %q", in, got, want)
		}
	}
	gs, _ := guestPath(short)
	gl, _ := guestPath(long)
	if gs != gl {
		t.Errorf("guest paths differ: %s (short) and %s (long)", gs, gl)
	}
}
