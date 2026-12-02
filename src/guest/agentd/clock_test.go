//go:build !windows

package main

import (
	"testing"
	"time"
)

func TestClockOff(t *testing.T) {
	host := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]bool{
		0: false, 500 * time.Millisecond: false, -999 * time.Millisecond: false,
		2 * time.Second: true, -10 * time.Minute: true, // behind after a Mac sleep
	} {
		if got := clockOff(host.Add(d), host); got != want {
			t.Errorf("guest %v off: got %v, want %v", d, got, want)
		}
	}
}
