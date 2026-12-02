package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Logf records what happens to a running machine for debugging, but isn't
// for the terminal: state changes, clock syncs, the guest not answering.
var Logf = func(format string, args ...any) {}

// Config describes one VM. On macOS the calling binary must be signed with the
// com.apple.security.virtualization entitlement (see vz.entitlements).
type Config struct {
	Kernel     string // uncompressed kernel image: arm64 on macOS, x86_64 on Linux
	Initrd     string // empty: boot from Disk instead, with agentd as /sbin/agentd on it
	Cmdline    string // kernel command line; empty means the default for the boot kind
	CPUs       uint
	MemoryMiB  uint64
	ConsoleLog string // the guest's serial console is written to this file
	Disk       string // optional raw disk image file, seen by the guest as rootDev
	// NAT gives the guest a network card with NAT to the outside. Only the
	// image builder sets it: runtime VMs have no network card at all.
	NAT bool
	// Shares are host folders the guest can mount with mount -t virtiofs <tag> <dir>,
	// or on Windows, where they are Plan 9 shares, with agentd's "mount9p" op.
	Shares []Share
}

// Share is a Mac folder shared into the guest over virtio-fs.
type Share struct {
	Tag      string
	Path     string
	ReadOnly bool
}

const (
	defaultCmdline = "console=" + consoleDev + " quiet"
	// diskBootArgs mount the disk as / and run agentd from it as init.
	diskBootArgs = "root=" + rootDev + " rw init=/sbin/agentd"
)

// kernelCmdline is the kernel command line for cfg. With an initrd the kernel
// runs its /init (agentd); without one it boots from the disk.
func kernelCmdline(cfg Config) (string, error) {
	if cfg.Cmdline != "" {
		return cfg.Cmdline, nil
	}
	if cfg.Initrd != "" {
		return defaultCmdline, nil
	}
	if cfg.Disk == "" {
		return "", errors.New("nothing to boot: set an initrd or a disk")
	}
	return defaultCmdline + " " + diskBootArgs, nil
}

// maxTagLen is the longest virtio-fs tag the device accepts.
const maxTagLen = 36

// checkShares catches share mistakes with a clear message before
// Virtualization.framework rejects them with a vague one.
func checkShares(shares []Share) error {
	seen := map[string]bool{}
	for _, sh := range shares {
		switch {
		case sh.Tag == "" || len(sh.Tag) > maxTagLen:
			return fmt.Errorf("share %s: tag %q must be 1 to %d bytes", sh.Path, sh.Tag, maxTagLen)
		case seen[sh.Tag]:
			return fmt.Errorf("share tag %q used twice", sh.Tag)
		case !filepath.IsAbs(sh.Path):
			return fmt.Errorf("share %s: path must be absolute", sh.Path)
		}
		seen[sh.Tag] = true
		if fi, err := os.Stat(sh.Path); err != nil {
			return fmt.Errorf("share %s: %w", sh.Tag, err)
		} else if !fi.IsDir() {
			return fmt.Errorf("share %s: %s is not a directory", sh.Tag, sh.Path)
		}
	}
	return nil
}

// DiskDev is Config.Disk's device in the guest: /dev/vda (virtio) on macOS
// and Linux, /dev/sda (Hyper-V's synthetic SCSI) on Windows.
const DiskDev = rootDev

// Plan9Shares says how the guest mounts Config.Shares: false for virtio-fs
// (macOS, Linux), mounted with mount -t virtiofs <tag>; true for Plan 9
// (Windows), mounted with agentd's "mount9p" op (see Machine.Call).
const Plan9Shares = sharesArePlan9
