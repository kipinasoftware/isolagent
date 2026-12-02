//go:build windows

package image

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio/vhd"
)

// DiskExt is a built image's file name extension: on Windows a dynamic VHDX
// holding the ext4 filesystem. Hyper-V refuses sparse files, and a dynamic
// VHDX is what grows only as the image fills it; Windows tells VHDX from
// other disks by this extension.
const DiskExt = ".vhdx"

// buildingPath is where an image is built before it replaces out. It keeps
// the .vhdx extension, which the disk needs.
func buildingPath(out string) string { return strings.TrimSuffix(out, DiskExt) + ".building" + DiskExt }

// newDisk creates the builder's empty disk: a dynamic VHDX of size bytes,
// in 1 MiB blocks so that small scattered writes grow it little.
func newDisk(path string, size int64) error {
	if !strings.HasSuffix(path, DiskExt) {
		return fmt.Errorf("%s: an image on Windows must be a %s file", path, DiskExt)
	}
	if size <= 0 || size%(1<<30) != 0 {
		return fmt.Errorf("disk size %d: want whole GiB", size)
	}
	// virtdisk takes no forward slashes, which Go programs often hold.
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	return vhd.CreateVhdx(abs, uint32(size>>30), 1)
}
