package main

import (
	"os"
	"strconv"
	"testing"
	"time"
)

// Sets the real clock, so it needs root: it only really runs under make test-guest.
func TestSyncClock(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run make test-guest")
	}
	// Round(0) drops Go's monotonic clock reading, which ignores wall-clock
	// changes by design, so comparisons below use the wall clock.
	ahead := time.Now().Round(0).Add(10 * time.Minute)
	defer syncClock(strconv.FormatInt(time.Now().Add(-10*time.Minute).UnixNano(), 10)) // put it back

	changed, err := syncClock(strconv.FormatInt(ahead.UnixNano(), 10))
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	if d := time.Now().Round(0).Sub(ahead); d > 5*time.Second || d < -5*time.Second {
		t.Errorf("clock is %v from the time it was set to", d)
	}
	if changed, _ := syncClock(strconv.FormatInt(time.Now().UnixNano(), 10)); changed {
		t.Error("changed a clock that was already right")
	}
	if _, err := syncClock("soon"); err == nil {
		t.Error("a bad value was accepted")
	}
}
