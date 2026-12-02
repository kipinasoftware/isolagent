//go:build unix

package image

import "os"

// DiskExt is a built image's file name extension: a raw ext4 filesystem.
const DiskExt = ".ext4"

// buildingPath is where an image is built before it replaces out.
func buildingPath(out string) string { return out + ".building" }

// newDisk creates the builder's empty disk: a sparse file of size bytes,
// which only takes the space the image fills.
func newDisk(path string, size int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = f.Truncate(size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
