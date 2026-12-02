//go:build !windows

package main

import "time"

// maxDrift is how far the guest clock may be off before agentd sets it. A
// Mac sleep pauses the VM, and the guest clock falls behind by the sleep.
const maxDrift = time.Second

// clockOff reports whether the guest clock is far enough from the host's to set it.
func clockOff(guest, host time.Time) bool {
	d := guest.Sub(host)
	return d > maxDrift || d < -maxDrift
}
