//go:build windows

package image

import "io/fs"

// copyMode is the mode COPY gives a file without --chmod. Windows files have
// no Unix modes (Go reports 0666 for all of them), so this is what Docker
// does with a build context from Windows: 0755, which keeps scripts
// runnable. --chmod sets a narrower mode.
func copyMode(fs.FileInfo) fs.FileMode { return 0o755 }
