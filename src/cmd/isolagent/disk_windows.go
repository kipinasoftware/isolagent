//go:build windows

package main

import (
	"path/filepath"

	"github.com/Microsoft/go-winio/vhd"
)

// cloneFile makes dst a copy-on-write clone of the image src: a differencing
// VHDX whose parent is src. It's instant and takes only the space the run
// writes; src isn't written to. (Hyper-V refuses sparse files, so the sparse
// copy of the other platforms isn't an option.) dst must not exist.
func cloneFile(src, dst string) error {
	// virtdisk takes no forward slashes; the parent's path is stored in dst.
	src, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	if dst, err = filepath.Abs(dst); err != nil {
		return err
	}
	return vhd.CreateDiffVhd(dst, src, 1)
}
