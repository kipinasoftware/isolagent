package instance

import (
	"fmt"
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

// validName is what a name given with --name may be: the form of a flavor
// name, which is safe in file names and in the paths built from it.
var validName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckName says whether name can be a sandbox's name when the caller picks
// it (--name) instead of taking Name's.
func CheckName(name string) error {
	if !validName.MatchString(name) || len(name) > 64 {
		return fmt.Errorf("name %q: use lowercase letters, digits and single dashes, 64 characters at most", name)
	}
	return nil
}
