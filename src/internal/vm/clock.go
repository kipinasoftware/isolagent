package vm

import (
	"errors"
	"strconv"
	"time"
)

// KeepClock sends the host's time to agentd now and then every interval,
// until stop is closed, so the guest clock is set right again after the Mac
// slept (which pauses the VM). Sleeps, and the guest not answering, go to Logf.
func (m *Machine) KeepClock(stop <-chan struct{}, every time.Duration) {
	failing := false
	last := time.Now()
	send := func() {
		// Round(0) compares wall clocks: the monotonic clock stops while the Mac sleeps.
		if gap := time.Now().Round(0).Sub(last.Round(0)); gap > 2*every {
			Logf("%v since the last clock sync: the Mac slept, or the VM was paused", gap.Round(time.Second))
		}
		last = time.Now()
		resp, err := m.Call("clock", strconv.FormatInt(time.Now().UnixNano(), 10))
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		switch {
		case err != nil && !failing:
			Logf("guest doesn't answer clock syncs: %v", err)
		case err == nil && failing:
			Logf("guest answers clock syncs again")
		case err == nil && resp.Output != "":
			Logf("guest %s", resp.Output)
		}
		failing = err != nil
	}
	send()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			send()
		}
	}
}
