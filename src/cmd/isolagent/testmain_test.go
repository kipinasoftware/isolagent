package main

import (
	"os"
	"testing"
)

// Tests give config.Path a temporary home. ISOLAGENT_CONFIG, and on Linux
// XDG_CONFIG_HOME, would point it at the tester's real config instead: unset
// them, so a test that writes config.toml writes the temporary one.
func TestMain(m *testing.M) {
	if os.Getenv(pipesChildEnv) != "" {
		os.Exit(pipesChild())
	}
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Unsetenv("ISOLAGENT_CONFIG")
	os.Exit(m.Run())
}
