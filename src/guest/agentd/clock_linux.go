package main

import (
	"fmt"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// syncClock sets the guest clock to host (Unix nanoseconds, from the host's
// "clock" request) when it's more than maxDrift off. It reports whether it
// changed the clock.
func syncClock(hostNanos string) (bool, error) {
	n, err := strconv.ParseInt(hostNanos, 10, 64)
	if err != nil {
		return false, fmt.Errorf("bad clock value %q", hostNanos)
	}
	host := time.Unix(0, n)
	if !clockOff(time.Now(), host) {
		return false, nil
	}
	ts := unix.NsecToTimespec(host.UnixNano())
	return true, unix.ClockSettime(unix.CLOCK_REALTIME, &ts)
}
