package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// approveProject decides whether a project file is used. The agent can write
// the project directory, so a file it edited could open egress or Mac ports
// on the next start: a file you approved before (same content) is used, a
// new or changed one is shown and needs a yes. The approval is the file's
// hash in the instance dir, which the VM can't reach.
func approveProject(p *config.Settings, workdir, instDir string, in io.Reader, out io.Writer) (bool, error) {
	sum := sha256.Sum256(p.Raw)
	hash := hex.EncodeToString(sum[:])
	approved := filepath.Join(instDir, "project-approved")
	old, err := os.ReadFile(approved)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if string(bytes.TrimSpace(old)) == hash {
		return true, nil
	}
	// Colored on a terminal: the file stands out from the text around it.
	c := useColor(out)
	fmt.Fprintf(out, "%s %s\n----\n%s\n----\n", paint(c, bold, filepath.Join(workdir, config.ProjectFile)),
		paint(c, yellow, "is new or changed since you last approved it:"), paint(c, cyan, string(bytes.TrimRight(p.Raw, "\n"))))
	fmt.Fprintln(out, paint(c, yellow, "It can let the sandbox reach more hosts and Mac ports, share Mac folders read-only, and runs its setup commands in the sandbox."))
	if !confirm(in, out, paint(c, bold, "Use it? [y/N]")+" ") {
		return false, nil
	}
	return true, os.WriteFile(approved, []byte(hash+"\n"), 0o600)
}

// runSetup runs a project's setup commands in order, each in its own session
// as the image user in /work, with env (the proxy settings). It stops at the
// first that fails.
func runSetup(run func(proto.SessionHeader) (int, error), cmds, env []string) error {
	for _, c := range cmds {
		code, err := run(proto.SessionHeader{Argv: []string{"sh", "-c", c}, ExtraEnv: env})
		if err != nil {
			return fmt.Errorf("setup %q: %w", c, err)
		}
		if code != 0 {
			return fmt.Errorf("setup %q exited with %d", c, code)
		}
	}
	return nil
}
