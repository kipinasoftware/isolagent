//go:build windows

package vm

// consoleDev is the guest's serial console on the kernel command line: the
// Hyper-V utility VM's first COM port, which HCS connects to a named pipe.
const consoleDev = "ttyS0"

// rootDev is the disk (Config.Disk) in the guest: the first disk on the
// VM's synthetic SCSI controller.
const rootDev = "/dev/sda"

// sharesArePlan9: shares are Hyper-V's Plan 9 server's, mounted by agentd (op "mount9p").
const sharesArePlan9 = true
