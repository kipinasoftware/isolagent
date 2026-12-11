package image

import "golang.org/x/sys/unix"

// appleSilicon asks the hardware rather than trusting runtime.GOARCH: an amd64
// build of isolagent runs under Rosetta on Apple Silicon, whose VMs are still
// arm64. Intel Macs don't have hw.optional.arm64 at all.
func appleSilicon() bool {
	v, err := unix.SysctlUint32("hw.optional.arm64")
	return err == nil && v == 1
}
