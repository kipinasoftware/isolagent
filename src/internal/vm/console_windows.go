//go:build windows

package vm

// consoleDev is the guest's serial console on the kernel command line: the
// Hyper-V utility VM's first COM port, which HCS connects to a named pipe.
const consoleDev = "ttyS0"
