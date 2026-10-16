// Package instance prepares one sandbox for a project directory: which host
// folders it shares, which host files it gets, and setting both up in the guest.
package instance

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/flavor"
)

// Share is a Mac folder shared into the guest over virtio-fs.
type Share struct {
	Tag   string // virtio-fs tag, how the guest names it when mounting
	Host  string
	Guest string
}

// File is a Mac file copied into the guest at start.
type File struct{ Host, Guest string }

// Plan is what one sandbox for a workdir gets from the Mac.
type Plan struct {
	Flavor  flavor.Flavor
	Workdir string   // the Mac folder that appears as /work
	Shares  []Share  // work first
	Files   []File   // only host files that exist
	Env     []string // env the agent needs for this sandbox's state layout
	Notes   []string // things to tell the user, like a worktree being detected
}

// NewPlan decides the shares and files for a sandbox started in workdir:
//   - workdir is shared as /work, except when it's the home dir itself: then
//     ~/sandbox is, so the agent doesn't get your whole home;
//   - a git worktree also gets its main repository's .git, at the same
//     absolute path, so the worktree's .git file still points somewhere real;
//   - the flavor's state folder, shared by all its sandboxes, holds the agent's
//     state across runs;
//   - an agent that keeps its state in one SQLite database (flavor.DB) gets
//     its own copy per sandbox, under instances/<name>/ in that folder.
//
// It creates ~/sandbox, the state folder and the sandbox's database if
// they're missing.
func NewPlan(workdir, home, stateRoot string, f flavor.Flavor) (*Plan, error) {
	workdir, err := filepath.Abs(workdir)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(workdir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", workdir)
	}

	p := &Plan{Flavor: f, Workdir: Workdir(workdir, home)}
	if p.Workdir != workdir {
		if err := os.MkdirAll(p.Workdir, 0o755); err != nil {
			return nil, err
		}
		p.Notes = append(p.Notes, "launched from your home dir: sharing ~/sandbox as /work instead of your whole home")
	}
	p.Shares = append(p.Shares, Share{Tag: "work", Host: p.Workdir, Guest: "/work"})

	if main, note := worktreeMainGit(p.Workdir); main != "" {
		p.Shares = append(p.Shares, Share{Tag: "gitmain", Host: main, Guest: main})
		p.Notes = append(p.Notes, note)
	} else if note != "" {
		p.Notes = append(p.Notes, note)
	}

	state := filepath.Join(stateRoot, f.Name)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	p.Shares = append(p.Shares, Share{Tag: "state", Host: state, Guest: f.StateDir})

	if f.DB != nil {
		name := Name(f, p.Workdir)
		if err := instanceDB(filepath.Join(state, f.DB.File), filepath.Join(state, "instances", name, f.DB.File)); err != nil {
			return nil, err
		}
		p.Env = append(p.Env, f.DB.Env+"="+path.Join(f.StateDir, "instances", name, f.DB.File))
	}

	for _, hf := range f.HostFiles {
		if fi, err := os.Stat(hf.Host); err == nil && fi.Mode().IsRegular() {
			p.Files = append(p.Files, File{Host: hf.Host, Guest: hf.Guest})
		}
	}
	return p, nil
}

// instanceDB makes sure the sandbox's database at db exists: when it doesn't,
// and the flavor-wide database shared exists (from before databases were per
// sandbox), db starts as a copy of it, with its write-ahead log, so earlier
// sessions and logins carry over. Otherwise the agent creates db itself.
func instanceDB(shared, db string) error {
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(db); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(shared); err != nil {
		return nil // no earlier database to carry over
	}
	// The WAL first: a database without its pending log would silently lack
	// the newest writes, while a log without its database is ignored.
	if err := copyFile(shared+"-wal", db+"-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return copyFile(shared, db)
}

// copyFile copies src to dst, mode 0600, through a temporary file next to
// dst, so a failed copy leaves no half-written database behind.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// Workdir is the Mac folder a sandbox started in dir works on: dir itself,
// or ~/sandbox when dir is the home dir.
func Workdir(dir, home string) string {
	if filepath.Clean(dir) == filepath.Clean(home) {
		return filepath.Join(home, "sandbox")
	}
	return dir
}

// worktreeMainGit returns the main repository's .git dir when dir is a git
// worktree, whose .git is a file reading "gitdir: <main>/.git/worktrees/<name>".
// The note explains what was found, or warns when the main .git is missing.
func worktreeMainGit(dir string) (main, note string) {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", "" // no .git, or a .git directory: a normal repository or none
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return "", ""
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	main, _, _ = strings.Cut(filepath.Clean(gitdir), string(filepath.Separator)+"worktrees"+string(filepath.Separator))
	if fi, err := os.Stat(main); err != nil || !fi.IsDir() { // #nosec G703 -- read-only existence check of the path the user's own .git file names
		return "", fmt.Sprintf("warning: %s/.git points at %s, which doesn't exist: git won't work inside", dir, gitdir)
	}
	return main, "git worktree: also sharing " + main
}
