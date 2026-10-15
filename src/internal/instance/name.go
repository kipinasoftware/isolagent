package instance

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/flavor"
)

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// Name is a sandbox's name: the flavor plus the project dir's name, so every
// project and every worktree gets its own (claude-sandbox-my-repo).
func Name(f flavor.Flavor, workdir string) string {
	return f.Name + "-" + strings.TrimSuffix(nonAlnum.ReplaceAllString(filepath.Base(workdir), "-"), "-")
}

// Dir is where a sandbox keeps its files on the Mac, such as its egress log.
func Dir(configDir, name string) string {
	return filepath.Join(configDir, "isolagent", "instances", name)
}

// EgressLog is the path of a sandbox's egress log.
func EgressLog(configDir, name string) string {
	return filepath.Join(Dir(configDir, name), "egress.log")
}
