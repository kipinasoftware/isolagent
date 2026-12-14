package main

import (
	"os"
	"testing"
)

// Tests give config.Path a temporary home. ISOLAGENT_CONFIG and
// XDG_CONFIG_HOME would point it at the tester's real config instead, and
// XDG_DATA_HOME the data on macOS: unset them, so a test writes temporary files.
func TestMain(m *testing.M) {
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Unsetenv("XDG_DATA_HOME")
	os.Unsetenv("ISOLAGENT_CONFIG")
	os.Exit(m.Run())
}
