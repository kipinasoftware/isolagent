package vmdir

import "testing"

func TestPID(t *testing.T) {
	tests := []struct {
		name string
		pid  int
		ok   bool
	}{
		{"isolagent-vm-1234-567890", 1234, true},
		{"isolagent-vm-1-a", 1, true},
		{Prefix(42) + "abc123", 42, true},
		{"isolagent-vm-1967558345", 0, false}, // the old name, without a pid
		{"isolagent-vm-", 0, false},
		{"isolagent-vm--abc", 0, false},
		{"isolagent-vm-12x-abc", 0, false},
		{"isolagent-vm-12-", 0, false}, // nothing after the pid
		{"isolagent-12-abc", 0, false},
		{"xisolagent-vm-12-abc", 0, false},
		{"isolagent-vm-99999999999999999999-abc", 0, false}, // too big for a pid
		{"", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pid, ok := PID(tt.name)
			if pid != tt.pid || ok != tt.ok {
				t.Errorf("PID(%q) = %d, %v; want %d, %v", tt.name, pid, ok, tt.pid, tt.ok)
			}
		})
	}
}
