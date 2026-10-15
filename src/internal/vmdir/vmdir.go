// Package vmdir names the directory a Linux VM keeps its sockets in, so that
// the code that makes it (internal/vm) and the code that sweeps leftovers
// (internal/instance, for isolagent prune) agree on the name without depending
// on each other.
package vmdir

import (
	"fmt"
	"regexp"
	"strconv"
)

// A VM keeps its sockets in a directory under the temp dir, named after
// the supervisor process that owns it: isolagent-vm-<pid>-<random>. The pid is
// how isolagent prune tells a leftover directory (that process is gone, and
// its VMM and virtiofsd died with it) from a running VM's.

// Prefix is the name prefix for a VM directory made by process pid, as
// os.MkdirTemp wants it.
func Prefix(pid int) string { return fmt.Sprintf("isolagent-vm-%d-", pid) }

var dirName = regexp.MustCompile(`^isolagent-vm-(\d+)-.+$`)

// PID returns the pid in a VM directory's name, and false for any other name.
func PID(name string) (int, bool) {
	m := dirName.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return pid, true
}
