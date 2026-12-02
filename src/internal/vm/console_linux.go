//go:build linux

package vm

// consoleDev is the guest's serial console on the kernel command line:
// Cloud Hypervisor's serial port.
const consoleDev = "ttyS0"

// rootDev is the disk (Config.Disk) in the guest: the first virtio block device.
const rootDev = "/dev/vda"

// sharesArePlan9: shares are virtio-fs, mounted with mount(8).
const sharesArePlan9 = false
