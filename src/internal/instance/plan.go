// Package instance prepares one sandbox for a project directory: which host
// folders it shares, which host files it gets, and setting both up in the guest.
package instance

import (
	"cmp"
	"crypto/rand"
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

// Overlay is a file in a share that the guest sees with other content than
// the host's, bind-mounted over it by root: the host file stays as it is,
// and the agent can't change what the guest sees.
type Overlay struct{ Guest, Content string }

// GitSetting is one git config key and its value.
type GitSetting struct{ Key, Value string }

// Plan is what one sandbox for a workdir gets from the Mac.
type Plan struct {
	Flavor  flavor.Flavor
	Name    string // the sandbox's name: Options.Name, else Name(Flavor, Workdir)
	Workdir string // the Mac folder that appears as /work
	// GuestWorkdir is where Workdir is mounted: /work, or Workdir itself
	// with Options.SamePath.
	GuestWorkdir string
	Shares       []Share      // work first
	Overlays     []Overlay    // guest files shown with content of their own, over a share's
	GitConfig    []GitSetting // the guest's system git config, set by Setup
	Files        []File       // only host files that exist
	Env          []string     // env the agent needs for this sandbox's state layout
	Notes        []string     // things to tell the user, like a worktree being detected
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
	return NewPlanWith(workdir, home, stateRoot, f, Options{})
}

// Options are what the caller of a start chooses, on the command line.
type Options struct {
	// Name is the sandbox's name, instead of Name(flavor, workdir); checked
	// with CheckName.
	Name string
	// SamePath mounts the workdir at its host path in the guest instead of
	// /work, so paths mean the same on both sides.
	SamePath bool
}

// GuestWork is where the workdir is mounted without Options.SamePath.
const GuestWork = "/work"

// NewPlanWith is NewPlan with the caller's options.
func NewPlanWith(workdir, home, stateRoot string, f flavor.Flavor, o Options) (*Plan, error) {
	if o.Name != "" {
		if err := CheckName(o.Name); err != nil {
			return nil, err
		}
	}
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
	p := &Plan{Flavor: f, Workdir: Workdir(workdir, home), GuestWorkdir: GuestWork}
	p.Name = cmp.Or(o.Name, Name(f, p.Workdir))
	if p.Workdir != workdir {
		if err := os.MkdirAll(p.Workdir, 0o755); err != nil {
			return nil, err
		}
		p.Notes = append(p.Notes, "launched from your home dir: sharing ~/sandbox as /work instead of your whole home")
	}
	if o.SamePath {
		// The guest path is the one the caller named; the folder behind it
		// may be reached through a symlink (/tmp on a Mac).
		guest, why := guestPathFor(p.Workdir, home)
		if why != "" {
			return nil, fmt.Errorf("--same-path: %s %s", p.Workdir, why)
		}
		if withinGuest(f.StateDir, guest) || withinGuest(guest, f.StateDir) {
			return nil, fmt.Errorf("--same-path: %s overlaps %s, where the agent's state is mounted", guest, f.StateDir)
		}
		p.GuestWorkdir = guest
	}
	p.Shares = append(p.Shares, Share{Tag: "work", Host: p.Workdir, Guest: p.GuestWorkdir})

	if main, gitdir, written, note := worktreeMainGit(p.Workdir); main != "" {
		// With SamePath a worktree inside its main repository's folder has
		// its .git covered by the workdir's own share already.
		guest, err := guestPath(main)
		if err != nil {
			return nil, err
		}
		if !p.overlaps(guest) {
			p.Shares = append(p.Shares, Share{Tag: "gitmain", Host: main, Guest: guest})
			p.Notes = append(p.Notes, note)
		}
		p.fixGitdir(gitdir, written)
	} else if note != "" {
		p.Notes = append(p.Notes, note)
	}

	state := filepath.Join(stateRoot, cmp.Or(f.State, f.Name))
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	p.Shares = append(p.Shares, Share{Tag: "state", Host: state, Guest: f.StateDir})

	if f.DB != nil {
		name := p.Name
		if err := instanceDB(state, f.DB.File, filepath.Join("instances", name, f.DB.File)); err != nil {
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
		note, _ := p.addShare(d, home, "ro", true)
		p.Notes = append(p.Notes, "read_only "+d+": "+note)
	}
	p.listReadOnly()
}

// AddShares shares the folders a start's flags name, each at its host path:
// rw (--share) and gitDirs (--git-dir, a repository's .git whose worktrees
// are, or will be, in a shared folder) read-write, ro (--read-only)
// read-only. The rules are AddReadOnly's, but these are the caller's own
// words, so a folder that can't be shared is an error, not a note. One that
// a read-write share at the same path already covers is fine: with
// --same-path, a project's own .git is. Read-write shares come only from
// flags, never from a settings file: a project's file is the agent's to write.
func (p *Plan) AddShares(rw, ro, gitDirs []string, home string) error {
	for _, k := range []struct {
		flag, tag string
		dirs      []string
		readOnly  bool
	}{{"--share", "rw", rw, false}, {"--git-dir", "gitdir", gitDirs, false}, {"--read-only", "ro", ro, true}} {
		for _, d := range k.dirs {
			note, ok := p.addShare(d, home, k.tag, k.readOnly)
			if !ok {
				return fmt.Errorf("%s %s: %s", k.flag, d, strings.TrimSuffix(note, ", skipped"))
			}
			p.Notes = append(p.Notes, k.flag+" "+d+": "+note)
		}
	}
	p.listReadOnly()
	return nil
}

// listReadOnly sets ISOLAGENT_READ_ONLY from the plan's read-only shares.
func (p *Plan) listReadOnly() {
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

// addShare adds one folder at its host path, tagged tag plus a number, and
// says what happened; ok is false when it wasn't shared.
func (p *Plan) addShare(d, home, tag string, readOnly bool) (note string, ok bool) {
	switch {
	case d == "~" || strings.HasPrefix(d, "~/"):
		d = filepath.Join(home, d[1:])
	case !filepath.IsAbs(d) && !strings.HasPrefix(d, "/") && !strings.HasPrefix(d, string(filepath.Separator)):
		d = filepath.Join(p.Workdir, d) // not /x: on Windows that has no drive letter, and guestPath refuses it
	}
	named := filepath.Clean(d) // the host path as named, before symlinks
	guest, why := guestPathFor(named, home)
	if why != "" {
		return why + ", skipped", false
	}
	host, err := filepath.EvalSymlinks(named)
	if errors.Is(err, fs.ErrNotExist) {
		return "not on this machine, skipped", false
	} else if err != nil {
		return "skipped: " + err.Error(), false
	}
	if fi, err := os.Stat(host); err != nil || !fi.IsDir() {
		return "not a directory, skipped", false
	}
	n := 0
	for _, sh := range p.Shares {
		// In a folder the sandbox can write (the project, a read-write
		// share), the guest can swap a folder for a symlink: one that leads
		// out of it would share whatever host folder the guest chose.
		if !sh.ReadOnly && (withinHost(named, sh.Host) || withinHost(named, resolved(sh.Host))) && !withinHost(host, resolved(sh.Host)) {
			return "leads out of " + sh.Host + " through a symlink, which the sandbox can change, skipped", false
		}
		// Inside a read-write share of the same folder at its own path,
		// there's nothing to add for another read-write one.
		if !readOnly && !sh.ReadOnly && withinGuest(guest, sh.Guest) && atOwnPath(sh) && withinHost(host, resolved(sh.Host)) {
			return "already shared, inside " + sh.Guest, true
		}
		if withinGuest(guest, sh.Guest) || withinGuest(sh.Guest, guest) {
			return "overlaps " + sh.Guest + ", which is already shared, skipped", false
		}
		if strings.HasPrefix(sh.Tag, tag) {
			n++
		}
	}
	p.Shares = append(p.Shares, Share{Tag: fmt.Sprintf("%s%d", tag, n), Host: host, Guest: guest, ReadOnly: readOnly})
	where := "at the same path"
	if guest != named { // Windows: C:\x appears as /c/x
		where = "as " + guest
	}
	if readOnly {
		return "shared read-only " + where, true
	}
	return "shared " + where, true
}

// guestPathFor is where the host folder named (absolute, clean, as named,
// before symlinks) appears in the guest, or why it can't: it's all of a
// disk or of home, it has no guest path, or the image has its own folders
// there.
func guestPathFor(named, home string) (guest, why string) {
	if filepath.Dir(named) == named || named == filepath.Clean(home) {
		return "", "is too much to share: name a folder inside it"
	}
	guest, err := guestPath(named)
	if err != nil {
		return "", "can't be shared: " + err.Error()
	}
	for _, s := range guestSystemDirs {
		if withinGuest(guest, s) {
			return "", "would hide the image's " + s
		}
	}
	return guest, ""
}

// atOwnPath says whether a share's guest path is its host folder's own, by
// guestPath's rule (rather than, say, /work).
func atOwnPath(sh Share) bool {
	h, ok := hostPath(sh.Guest)
	return ok && resolved(h) == resolved(sh.Host)
}

// resolved is path with its symlinks followed, or path itself when that fails.
func resolved(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// overlaps says whether a folder at the guest path is inside a share, or
// holds one.
func (p *Plan) overlaps(guest string) bool {
	for _, sh := range p.Shares {
		if withinGuest(guest, sh.Guest) || withinGuest(sh.Guest, guest) {
			return true
		}
	}
	return false
}

// WritableShare is the host folder of a read-write share that holds path,
// with symlinks followed on both sides, or "" when the guest can't write it.
func (p *Plan) WritableShare(path string) string {
	if path == "" {
		return ""
	}
	path = resolved(path)
	for _, sh := range p.Shares {
		if !sh.ReadOnly && withinHost(path, resolved(sh.Host)) {
			return sh.Host
		}
	}
	return ""
}

// ShareInfos is the plan's shares as an instance's Info lists them.
func (p *Plan) ShareInfos() []ShareInfo {
	var out []ShareInfo
	for _, sh := range p.Shares {
		out = append(out, ShareInfo{Host: sh.Host, Guest: sh.Guest, ReadOnly: sh.ReadOnly})
	}
	return out
}

// StateHost is the flavor's state folder on the host.
func (p *Plan) StateHost() string {
	for _, sh := range p.Shares {
		if sh.Tag == "state" {
			return sh.Host
		}
	}
	return ""
}

// instanceDB makes sure the sandbox's database db exists: when it doesn't,
// and the flavor-wide database shared exists (from before databases were per
// sandbox), db starts as a copy of it, with its write-ahead log, so earlier
// sessions and logins carry over. Otherwise the agent creates db itself.
// Both are paths in the flavor's state folder, which the guest can write, so
// everything goes through an os.Root on it: a symlink the guest planted can't
// make the host read or write outside it.
func instanceDB(state, shared, db string) error {
	root, err := os.OpenRoot(state)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		return fmt.Errorf("%s: %w", state, err)
	}
	if _, err := root.Stat(db); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", state, err)
	}
	if _, err := root.Stat(shared); err != nil {
		return nil // no earlier database to carry over, or not one inside the state folder
	}
	// The WAL first: a database without its pending log would silently lack
	// the newest writes, while a log without its database is ignored.
	if err := copyFile(root, shared+"-wal", db+"-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", state, err)
	}
	if err := copyFile(root, shared, db); err != nil {
		return fmt.Errorf("%s: %w", state, err)
	}
	return nil
}

// copyFile copies src to dst in root, mode 0600, through a temporary file
// next to dst, so a failed copy leaves no half-written database behind.
func copyFile(root *os.Root, src, dst string) error {
	in, err := root.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + "." + rand.Text() + ".tmp"
	out, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		root.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		root.Remove(tmp)
		return err
	}
	// Rename replaces dst itself, also when dst is a symlink, never its target.
	return root.Rename(tmp, dst)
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
func worktreeMainGit(dir string) (main, gitdir, written, note string) {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", "", "", "" // no .git, or a .git directory: a normal repository or none
	}
	written, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return "", "", "", ""
	}
	gitdir = written
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	main = filepath.Dir(filepath.Dir(gitdir))
	if filepath.Base(filepath.Dir(gitdir)) != "worktrees" {
		return "", "", "", fmt.Sprintf("warning: %s/.git points at %s, which isn't a git worktree's directory: not sharing it", dir, gitdir)
	}
	if fi, err := os.Stat(main); err != nil || !fi.IsDir() { // #nosec G703 -- read-only existence check of the path the user's own .git file names
		return "", "", "", fmt.Sprintf("warning: %s/.git points at %s, which doesn't exist: git won't work inside", dir, gitdir)
	}
	if !backLinked(gitdir, filepath.Join(dir, ".git")) {
		return "", "", "", fmt.Sprintf("warning: %s/.git points at %s, which doesn't name this worktree back: not sharing %s", dir, gitdir, main)
	}
	return main, gitdir, written, "git worktree: also sharing " + main
}

// fixGitdir overlays the worktree's .git file when the gitdir it names
// (written, as the file has it) doesn't lead to the worktree's directory
// (gitdir, on the host) in the guest: a Windows path (C:/...), or a relative
// one when the worktree is at /work rather than beside its repository.
func (p *Plan) fixGitdir(gitdir, written string) {
	guest, ok := p.guestOf(gitdir)
	if !ok {
		return
	}
	seen := ""
	switch {
	case strings.HasPrefix(written, "/"):
		seen = path.Clean(written)
	case !filepath.IsAbs(written) && filepath.VolumeName(written) == "":
		seen = path.Join(p.GuestWorkdir, filepath.ToSlash(written))
	}
	if seen != guest {
		p.Overlays = append(p.Overlays, Overlay{Guest: path.Join(p.GuestWorkdir, ".git"), Content: "gitdir: " + guest + "\n"})
	}
}

// guestOf is where the host path host appears in the guest, through the
// share it's in, if any.
func (p *Plan) guestOf(host string) (string, bool) {
	for _, sh := range p.Shares {
		for _, h := range []string{sh.Host, resolved(sh.Host)} {
			if withinHost(host, h) {
				rel, _ := filepath.Rel(h, host)
				return path.Join(sh.Guest, filepath.ToSlash(rel)), true
			}
		}
	}
	return "", false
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
