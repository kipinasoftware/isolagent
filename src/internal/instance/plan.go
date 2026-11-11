// Package instance prepares one sandbox for a project directory: which host
// folders it shares, which host files it gets, and setting both up in the guest.
package instance

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/flavor"
)

// Share is a Mac folder shared into the guest over virtio-fs.
type Share struct {
	Tag      string // virtio-fs tag, how the guest names it when mounting
	Host     string
	Guest    string
	ReadOnly bool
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

	if containsHome(workdir, home) {
		return nil, fmt.Errorf("%s contains your home folder: start isolagent in a project folder instead", workdir)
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

	state := filepath.Join(stateRoot, cmp.Or(f.State, f.Name))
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

// guestSystemDirs are the image's own folders, which a read-only share
// mounted over them would hide.
var guestSystemDirs = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/sys", "/usr"}

// AddReadOnly shares each of dirs read-only (read_only in a settings file),
// at the same path in the guest, so paths the agent finds in configs and docs
// work as on the host. A dir is absolute, ~/..., or relative to the project.
// One that isn't a directory here, is / or the home dir, or overlaps another
// share or the image's system folders is skipped with a note: a project file
// in a repo can name a sibling checkout a colleague doesn't have.
// ISOLAGENT_READ_ONLY lists them for the agent, colon-separated like PATH,
// so the flavor's entrypoint can tell it they're there.
func (p *Plan) AddReadOnly(dirs []string, home string) {
	for _, d := range dirs {
		p.Notes = append(p.Notes, "read_only "+d+": "+p.addReadOnly(d, home))
	}
	var paths []string
	for _, sh := range p.Shares {
		if sh.ReadOnly {
			paths = append(paths, sh.Guest)
		}
	}
	p.Env = slices.DeleteFunc(p.Env, func(e string) bool { return strings.HasPrefix(e, "ISOLAGENT_READ_ONLY=") })
	if len(paths) > 0 {
		p.Env = append(p.Env, "ISOLAGENT_READ_ONLY="+strings.Join(paths, ":"))
	}
}

func (p *Plan) addReadOnly(d, home string) string {
	switch {
	case d == "~" || strings.HasPrefix(d, "~/"):
		d = filepath.Join(home, d[1:])
	case !filepath.IsAbs(d):
		d = filepath.Join(p.Workdir, d)
	}
	guest := filepath.Clean(d)
	if guest == "/" || guest == filepath.Clean(home) {
		return "too much to share, skipped: name a folder inside it"
	}
	host, err := filepath.EvalSymlinks(guest)
	if errors.Is(err, fs.ErrNotExist) {
		return "not on this machine, skipped"
	} else if err != nil {
		return "skipped: " + err.Error()
	}
	if fi, err := os.Stat(host); err != nil || !fi.IsDir() {
		return "not a directory, skipped"
	}
	for _, s := range guestSystemDirs {
		if within(guest, s) {
			return "would hide the image's " + s + ", skipped"
		}
	}
	n := 0
	for _, sh := range p.Shares {
		if within(guest, sh.Guest) || within(sh.Guest, guest) {
			return "overlaps " + sh.Guest + ", which is already shared, skipped"
		}
		if sh.ReadOnly {
			n++
		}
	}
	p.Shares = append(p.Shares, Share{Tag: fmt.Sprintf("ro%d", n), Host: host, Guest: guest, ReadOnly: true})
	return "shared read-only at the same path"
}

// within says whether path a is b or inside it.
func within(a, b string) bool {
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/")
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
//
// "Is the home dir" is by file identity, not spelling: on a case-insensitive
// disk, through a symlink or in $PWD, home can be named differently.
func Workdir(dir, home string) string {
	if filepath.Clean(dir) == filepath.Clean(home) || sameDir(dir, home) {
		return filepath.Join(home, "sandbox")
	}
	return dir
}

// containsHome says whether dir is a folder above home (/, /Users), which
// would share all of home and more as /work. Checked by file identity too.
func containsHome(dir, home string) bool {
	for d := filepath.Dir(filepath.Clean(home)); ; d = filepath.Dir(d) {
		if sameDir(d, dir) {
			return true
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

// sameDir says whether a and b name the same existing directory.
func sameDir(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// worktreeMainGit returns the main repository's .git dir when dir is a git
// worktree, whose .git is a file reading "gitdir: <main>/worktrees/<name>".
// The note explains what was found, or warns when it isn't shared.
//
// The agent can rewrite dir/.git, and main becomes a read-write share, so
// the gitdir is trusted only when git's own back-link agrees: the worktree's
// directory in the main repository holds a gitdir file naming dir/.git.
// That file is outside the project, where the agent can't write.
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
	gitdir = filepath.Clean(gitdir)
	main = filepath.Dir(filepath.Dir(gitdir))
	if filepath.Base(filepath.Dir(gitdir)) != "worktrees" {
		return "", fmt.Sprintf("warning: %s/.git points at %s, which isn't a git worktree's directory: not sharing it", dir, gitdir)
	}
	if fi, err := os.Stat(main); err != nil || !fi.IsDir() { // #nosec G703 -- read-only existence check of the path the user's own .git file names
		return "", fmt.Sprintf("warning: %s/.git points at %s, which doesn't exist: git won't work inside", dir, gitdir)
	}
	if !backLinked(gitdir, filepath.Join(dir, ".git")) {
		return "", fmt.Sprintf("warning: %s/.git points at %s, which doesn't name this worktree back: not sharing %s", dir, gitdir, main)
	}
	return main, "git worktree: also sharing " + main
}

// backLinked says whether the worktree directory gitdir (<main>/worktrees/<name>)
// names dotgit, the worktree's .git file, in its gitdir file, as git writes it
// (an absolute path, or one relative to gitdir with worktree.useRelativePaths).
func backLinked(gitdir, dotgit string) bool {
	data, err := os.ReadFile(filepath.Join(gitdir, "gitdir")) // #nosec G304 G703 -- reads git's back-link to compare it; its content never leaves the host
	if err != nil {
		return false
	}
	back := strings.TrimSpace(string(data))
	if !filepath.IsAbs(back) {
		back = filepath.Join(gitdir, back)
	}
	a, errA := os.Stat(back) // #nosec G703 -- only compared with dotgit for identity
	b, errB := os.Stat(dotgit)
	return errA == nil && errB == nil && os.SameFile(a, b)
}
