//go:build linux

package vm

// consoleDev is the guest's serial console on the kernel command line:
// Cloud Hypervisor's serial port.
const consoleDev = "ttyS0"
