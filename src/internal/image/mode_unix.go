//go:build unix

package image

import "io/fs"

// copyMode is the mode COPY gives a file without --chmod: the source
// file's, as in Docker.
func copyMode(fi fs.FileInfo) fs.FileMode { return fi.Mode().Perm() }
