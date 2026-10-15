package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// cloneFile is an APFS clone of src at dst.
func cloneFile(src, dst string) error {
	if err := unix.Clonefile(src, dst, 0); err != nil {
		return fmt.Errorf("%w (the image must be on an APFS volume)", err)
	}
	return nil
}
