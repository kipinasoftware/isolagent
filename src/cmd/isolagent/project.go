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
	hash := projectHash(p, pf)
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
	fmt.Fprintln(out, paint(c, yellow, "It can let the sandbox reach more hosts and host ports, share host folders read-only, run setup commands, build the sandbox from a flavor in the project, and choose how the agent reaches its model (model_access)."))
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

// projectHash is what an approval is of: the project file's content and,
// with pf, its flavor's digest.
func projectHash(p *config.Settings, pf *projectFlavorSnap) string {
	content := p.Raw
	if pf != nil {
		content = append(slices.Clip(p.Raw), "\x00flavor\x00"+pf.digest...)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Exit codes of the commands that never ask (up, build --project, approve
// without --hash), for what the caller has to do before trying again.
const (
	exitNeedsApproval = 3 // a project file or flavor to review: isolagent approve --hash
	exitNeedsImage    = 4 // an image to build: isolagent build
)

// approvalNeeded is a project file (and flavor) nobody has approved, as a
// command that can't ask reports it: what to review, and the hash that
// isolagent approve takes.
type approvalNeeded struct {
	File string `json:"file"`
	Hash string `json:"hash"`
	// Diff is the file against the copy last approved for this sandbox, as
	// diff -u marks lines; with no such copy, every line is added.
	Diff       []string `json:"diff"`
	Flavor     string   `json:"flavor,omitempty"`      // the project's own flavor folder, when it names one
	FlavorDiff []string `json:"flavor_diff,omitempty"` // its files against the last approved snapshot
}

func (a *approvalNeeded) Error() string {
	what := a.File
	if a.Flavor != "" {
		what += " and its flavor " + a.Flavor
	}
	return fmt.Sprintf("%s: not approved in this content. Review it, then: isolagent approve --hash %s %s", what, a.Hash, filepath.Dir(a.File))
}

// imageNeeded is a flavor image that's missing, or was built from other
// content than the flavor has now.
type imageNeeded struct {
	Image   string `json:"image"`
	Flavor  string `json:"flavor"` // the flavor folder to build
	Stale   bool   `json:"stale"`
	Project string `json:"project,omitempty"` // the project whose own flavor it is
}

func (i *imageNeeded) Error() string {
	state, build := "doesn't exist", "isolagent build "+i.Flavor
	if i.Stale {
		state = "was built from the flavor's earlier content"
	}
	if i.Project != "" {
		build = "isolagent build --project " + i.Project
	}
	return fmt.Sprintf("image %s %s. Build it: %s", i.Image, state, build)
}

// approver decides whether a project's file and flavor are used: by asking
// on the terminal (run), or never asking (up), where what isn't approved
// comes back as an *approvalNeeded for the caller to act on.
type approver struct {
	in  io.Reader // nil: never ask
	out io.Writer
	// shared is the folder of approvals made with isolagent approve. Those
	// are of a content, wherever it is: several folders (the worktrees of
	// one repository, each with its own sandbox) can carry the same project
	// file, and it's reviewed once. An answer on the terminal still counts
	// for its own sandbox only.
	shared string
}

// sharedApprovals is where isolagent approve records what it approved.
func sharedApprovals(configDir string) string {
	return filepath.Join(configDir, "isolagent", "approved")
}

// project is approveProject, after looking for an approval made with
// isolagent approve. Such an approval is copied into instDir, so the next
// change is shown against it.
func (a approver) project(p *config.Settings, pf *projectFlavorSnap, workdir, instDir string) (bool, error) {
	hash := projectHash(p, pf)
	if _, err := os.Stat(filepath.Join(a.shared, hash)); a.shared != "" && err == nil {
		if err := os.WriteFile(filepath.Join(instDir, "project-approved.toml"), p.Raw, 0o600); err != nil {
			return false, err
		}
		return true, os.WriteFile(filepath.Join(instDir, "project-approved"), []byte(hash+"\n"), 0o600)
	}
	if a.in != nil {
		return approveProject(p, pf, workdir, instDir, a.in, a.out)
	}
	if old, err := os.ReadFile(filepath.Join(instDir, "project-approved")); err == nil && string(bytes.TrimSpace(old)) == hash {
		return true, nil
	}
	need, err := approvalRequest(p, pf, workdir, instDir, hash)
	if err != nil {
		return false, err
	}
	return false, need
}

// approvalRequest describes an unapproved project file for a caller that
// reviews it somewhere else than this terminal.
func approvalRequest(p *config.Settings, pf *projectFlavorSnap, workdir, instDir, hash string) (*approvalNeeded, error) {
	need := &approvalNeeded{File: filepath.Join(workdir, config.ProjectFile), Hash: hash}
	prev, err := os.ReadFile(filepath.Join(instDir, "project-approved.toml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	need.Diff = diffLines(string(prev), string(p.Raw))
	if need.Diff == nil {
		need.Diff = []string{}
	}
	if pf != nil {
		need.Flavor = pf.src
		old := pf.approvedDir
		if _, err := os.Stat(old); err != nil {
			// Never approved: every file is new.
			if old, err = os.MkdirTemp("", "isolagent-empty-"); err != nil {
				return nil, err
			}
			defer os.Remove(old)
		}
		if need.FlavorDiff, err = dirDiff(old, pf.dir); err != nil {
			return nil, err
		}
	}
	return need, nil
}

// recordApproval stores an approval made with isolagent approve: the hash,
// as a file holding what was approved.
func recordApproval(shared, hash string, raw []byte) error {
	if err := os.MkdirAll(shared, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(shared, hash), raw, 0o600)
}
