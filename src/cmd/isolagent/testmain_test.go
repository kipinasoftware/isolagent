package main

import (
	"os"
	"testing"
)

// Tests give config.Path a temporary home. On Linux it follows
// XDG_CONFIG_HOME instead, which would be the tester's real config folder:
// unset it, so a test that writes config.toml writes the temporary one.
func TestMain(m *testing.M) {
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Exit(m.Run())
}
