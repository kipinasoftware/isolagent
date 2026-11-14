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
	"slices"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

// approveProject decides whether a project file is used. The agent can write
// the project directory, so a file it edited could open egress or Mac ports
// on the next start: a file you approved before (same content) is used, a
// new or changed one is shown and needs a yes. The approval is the file's
// hash in the instance dir, which the VM can't reach, next to a copy of the
// file, so a change is shown as a diff against what you approved.
//
// With pf (the project's own flavor, from flavor = ...), the approval covers
// that flavor's snapshot too: its digest is part of the hash, and the prompt
// shows its diff against the last approved snapshot, or lists its files the
// first time.
func approveProject(p *config.Settings, pf *projectFlavorSnap, workdir, instDir string, in io.Reader, out io.Writer) (bool, error) {
	approvedContent := p.Raw
	if pf != nil {
		approvedContent = append(slices.Clip(p.Raw), "\x00flavor\x00"+pf.digest...)
	}
	sum := sha256.Sum256(approvedContent)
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
	path := paint(c, bold, filepath.Join(workdir, config.ProjectFile))
	approvedCopy := filepath.Join(instDir, "project-approved.toml")
	prev, err := os.ReadFile(approvedCopy)
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false, err
	case err != nil: // never approved (or approved before copies were kept): all of it
		fmt.Fprintf(out, "%s %s\n----\n%s\n----\n", path, paint(c, yellow, "is new or changed since you last approved it:"),
			paint(c, cyan, string(bytes.TrimRight(p.Raw, "\n"))))
	case bytes.Equal(prev, p.Raw):
		fmt.Fprintf(out, "%s %s\n", path, paint(c, yellow, "is unchanged."))
	default:
		fmt.Fprintf(out, "%s %s\n----\n", path, paint(c, yellow, "changed since you last approved it:"))
		printDiff(out, c, diffLines(string(prev), string(p.Raw)))
		fmt.Fprintln(out, "----")
	}
	if pf != nil {
		src := paint(c, bold, pf.src)
		if _, err := os.Stat(pf.approvedDir); err == nil {
			d, err := dirDiff(pf.approvedDir, pf.dir)
			if err != nil {
				return false, err
			}
			if len(d) == 0 {
				fmt.Fprintf(out, "%s %s %s\n", paint(c, yellow, "Its flavor"), src, paint(c, yellow, "is unchanged."))
			} else {
				fmt.Fprintf(out, "%s %s %s\n----\n", paint(c, yellow, "Its flavor"), src, paint(c, yellow, "changed since you last approved it:"))
				printDiff(out, c, d)
				fmt.Fprintln(out, "----")
			}
		} else {
			names := make([]string, len(pf.files))
			for i, f := range pf.files {
				names[i] = visible(f)
			}
			fmt.Fprintf(out, "%s %s\n----\n%s\n----\n", paint(c, yellow, "With the flavor it names, which builds the sandbox's image (review these files):"),
				src, paint(c, cyan, strings.Join(names, "\n")))
		}
	}
	fmt.Fprintln(out, paint(c, yellow, "It can let the sandbox reach more hosts and Mac ports, share Mac folders read-only, run setup commands, build the sandbox from a flavor in the project, and choose how the agent reaches its model (model_access)."))
	if !confirm(in, out, paint(c, bold, "Use it? [y/N]")+" ") {
		return false, nil
	}
	if err := os.WriteFile(approvedCopy, p.Raw, 0o600); err != nil {
		return false, err
	}
	return true, os.WriteFile(approved, []byte(hash+"\n"), 0o600)
}

// printDiff prints diffLines or dirDiff output: added lines green, removed
// red, file headers bold. Lines are made visible first: they come from files
// the agent can write, and the user decides from what the terminal shows.
func printDiff(out io.Writer, c bool, lines []string) {
	for _, l := range lines {
		l = visible(l)
		switch {
		case strings.HasPrefix(l, "+"):
			l = paint(c, green, l)
		case strings.HasPrefix(l, "-"):
			l = paint(c, red, l)
		case !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "…"):
			l = paint(c, bold, l)
		}
		fmt.Fprintln(out, l)
	}
}

// visible replaces control characters in s, which a terminal would act on
// (moving the cursor, erasing lines, retitling the window), with escapes like
// \x1b, so text from an untrusted file shows as text. Tabs stay.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0:
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			b.WriteRune(r) // invalid UTF-8 arrives as U+FFFD, which prints harmlessly
		}
	}
	return b.String()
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
