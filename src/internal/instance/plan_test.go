package instance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/testfs"
)

// fixture is a fake Mac: a home dir with some host files, and a state root.
type fixture struct{ home, stateRoot string }

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{home: t.TempDir(), stateRoot: t.TempDir()}
	// CLAUDE.md and .p10k.zsh exist; the two settings files don't.
	write(t, filepath.Join(f.home, ".claude/CLAUDE.md"), "my instructions")
	write(t, filepath.Join(f.home, ".p10k.zsh"), "p10k")
	os.MkdirAll(filepath.Join(f.home, ".claude/settings.json"), 0o755) // a directory, not a file: skipped
	return f
}

// flavor is claude-sandbox with its host files in the fixture home.
func (f fixture) flavor(t *testing.T) flavor.Flavor {
	t.Helper()
	fl, err := flavor.Get("claude-sandbox", &config.Config{FlavorsDir: f.home, HostClaudeDir: filepath.Join(f.home, ".claude"), P10kFile: filepath.Join(f.home, ".p10k.zsh")})
	if err != nil {
		t.Fatal(err)
	}
	return fl
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) plan(t *testing.T, workdir string) *Plan {
	t.Helper()
	p, err := NewPlan(workdir, f.home, f.stateRoot, f.flavor(t))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func shares(p *Plan) string {
	var s []string
	for _, sh := range p.Shares {
		s = append(s, fmt.Sprintf("%s:%s->%s", sh.Tag, sh.Host, sh.Guest))
	}
	return strings.Join(s, " ")
}

func TestPlanProjectDir(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/project")
	os.MkdirAll(project, 0o755)

	p := f.plan(t, project)
	state := filepath.Join(f.stateRoot, "claude-sandbox")
	if want := fmt.Sprintf("work:%s->/work state:%s->/home/claude/.claude-data", project, state); shares(p) != want {
		t.Errorf("shares:\n got  %s\n want %s", shares(p), want)
	}
	if fi, err := os.Stat(state); err != nil || !fi.IsDir() || (unixModes && fi.Mode().Perm() != 0o700) {
		t.Errorf("state folder: %v, %v", fi, err)
	}
	want := []File{
		{filepath.Join(f.home, ".claude/CLAUDE.md"), "/home/claude/.host-claude/CLAUDE.md"},
		{filepath.Join(f.home, ".p10k.zsh"), "/home/claude/.p10k.zsh"},
	}
	if fmt.Sprint(p.Files) != fmt.Sprint(want) {
		t.Errorf("files:\n got  %v\n want %v (missing ones and directories skipped)", p.Files, want)
	}
	if len(p.Notes) != 0 {
		t.Errorf("unexpected notes %q", p.Notes)
	}
}

func TestPlanHomeDir(t *testing.T) {
	f := newFixture(t)
	p := f.plan(t, f.home+"/") // a trailing slash is still the home dir
	sandbox := filepath.Join(f.home, "sandbox")
	if p.Workdir != sandbox || p.Shares[0].Host != sandbox || p.Shares[0].Guest != "/work" {
		t.Errorf("workdir %s, first share %+v; want ~/sandbox as /work", p.Workdir, p.Shares[0])
	}
	if fi, err := os.Stat(sandbox); err != nil || !fi.IsDir() {
		t.Errorf("~/sandbox not created: %v", err)
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "~/sandbox") {
		t.Errorf("notes %q", p.Notes)
	}
}

func TestPlanWorktree(t *testing.T) {
	tests := []struct {
		name   string
		gitdir func(main, wt string) string // the .git file's gitdir line
	}{
		{"absolute gitdir", func(main, wt string) string { return filepath.Join(main, ".git/worktrees/feat") }},
		{"relative gitdir", func(main, wt string) string { return "../main/.git/worktrees/feat" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			main := filepath.Join(f.home, "git/main")
			wt := filepath.Join(f.home, "git/wt")
			os.MkdirAll(filepath.Join(main, ".git/worktrees/feat"), 0o755)
			write(t, filepath.Join(wt, ".git"), "gitdir: "+tt.gitdir(main, wt)+"\n")
			write(t, filepath.Join(main, ".git/worktrees/feat/gitdir"), filepath.Join(wt, ".git")+"\n") // git's back-link

			p := f.plan(t, wt)
			mainGit := filepath.Join(main, ".git")
			if len(p.Shares) != 3 || p.Shares[1] != (Share{Tag: "gitmain", Host: mainGit, Guest: guestOf(t, mainGit)}) {
				t.Errorf("shares: %s", shares(p))
			}
			if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "git worktree") {
				t.Errorf("notes %q", p.Notes)
			}
			// The guest sees a .git file naming the worktree's directory
			// where it's shared, unless the one on the host already does:
			// an absolute Unix path does, a relative one doesn't from /work,
			// and a Windows one never does.
			fixed := []Overlay{{Guest: "/work/.git", Content: "gitdir: " + guestOf(t, mainGit) + "/worktrees/feat\n"}}
			if tt.name == "absolute gitdir" && runtime.GOOS != "windows" {
				fixed = nil
			}
			if !slices.Equal(p.Overlays, fixed) {
				t.Errorf("overlays %q, want %q", p.Overlays, fixed)
			}

			// At its own path beside the repository, a relative gitdir
			// leads to the right place in the guest too.
			same, err := NewPlanWith(wt, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true})
			if err != nil {
				t.Fatal(err)
			}
			if tt.name == "relative gitdir" && len(same.Overlays) != 0 {
				t.Errorf("--same-path overlays %q, want none", same.Overlays)
			}
		})
	}
}

func TestPlanBrokenWorktree(t *testing.T) {
	f := newFixture(t)
	wt := filepath.Join(f.home, "wt")
	nowhere := filepath.Join(f.home, "nowhere")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(nowhere, ".git/worktrees/feat")+"\n")
	p := f.plan(t, wt)
	if len(p.Shares) != 2 {
		t.Errorf("shares: %s; want no gitmain", shares(p))
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "warning") || !strings.Contains(p.Notes[0], nowhere) {
		t.Errorf("notes %q", p.Notes)
	}
}

// The same as TestPlanWorktree, with a worktree made by git itself.
func TestPlanRealGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	f := newFixture(t)
	main := filepath.Join(f.home, "repo")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	os.MkdirAll(main, 0o755)
	run(main, "init", "-q")
	run(main, "commit", "-q", "--allow-empty", "-m", "first")
	run(main, "worktree", "add", "-q", filepath.Join(f.home, "feature"))

	p := f.plan(t, filepath.Join(f.home, "feature"))
	mainGit, _ := filepath.EvalSymlinks(filepath.Join(main, ".git")) // git writes the real path (macOS temp dirs are behind a symlink)
	if len(p.Shares) != 3 || p.Shares[1].Tag != "gitmain" || p.Shares[1].Host != mainGit || p.Shares[1].Guest != guestOf(t, mainGit) {
		t.Errorf("shares: %s; want gitmain %s", shares(p), mainGit)
	}
	// Git for Windows writes C:/...: the guest gets a .git file of its own.
	if runtime.GOOS == "windows" {
		want := []Overlay{{Guest: "/work/.git", Content: "gitdir: " + guestOf(t, mainGit) + "/worktrees/feature\n"}}
		if !slices.Equal(p.Overlays, want) {
			t.Errorf("overlays %q, want %q", p.Overlays, want)
		}
	} else if len(p.Overlays) != 0 {
		t.Errorf("overlays %q, want none", p.Overlays)
	}
}

// opencodeFlavor is opencode-sandbox, whose state is one SQLite database.
func (f fixture) opencodeFlavor(t *testing.T) flavor.Flavor {
	t.Helper()
	fl, err := flavor.Get("opencode-sandbox", &config.Config{FlavorsDir: f.home, HostClaudeDir: filepath.Join(f.home, ".claude"), P10kFile: filepath.Join(f.home, ".p10k.zsh")})
	if err != nil {
		t.Fatal(err)
	}
	return fl
}

func TestPlanInstanceDB(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/my.project")
	os.MkdirAll(project, 0o755)
	state := filepath.Join(f.stateRoot, "opencode-sandbox")
	db := filepath.Join(state, "instances/opencode-sandbox-my-project/opencode.db")

	// A first sandbox, with no earlier database: the agent creates its own.
	p, err := NewPlan(project, f.home, f.stateRoot, f.opencodeFlavor(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"OPENCODE_DB=/home/opencode/.local/share/opencode/instances/opencode-sandbox-my-project/opencode.db"}; fmt.Sprint(p.Env) != fmt.Sprint(want) {
		t.Errorf("env %q, want %q", p.Env, want)
	}
	if fi, err := os.Stat(filepath.Dir(db)); err != nil || !fi.IsDir() || (unixModes && fi.Mode().Perm() != 0o700) {
		t.Errorf("instance folder: %v, %v", fi, err)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Errorf("database created without anything to copy: %v", err)
	}
	if len(p.Shares) != 2 || p.Shares[1] != (Share{Tag: "state", Host: state, Guest: "/home/opencode/.local/share/opencode"}) {
		t.Errorf("shares: %s", shares(p))
	}

	// A flavor-wide database from before: copied, with its WAL, once.
	write(t, filepath.Join(state, "opencode.db"), "shared db")
	write(t, filepath.Join(state, "opencode.db-wal"), "shared wal")
	if _, err := NewPlan(project, f.home, f.stateRoot, f.opencodeFlavor(t)); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{db: "shared db", db + "-wal": "shared wal"} {
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", file, got, err, want)
		}
	}
	if fi, _ := os.Stat(db); unixModes && fi.Mode().Perm() != 0o600 {
		t.Errorf("database mode %v", fi.Mode())
	}
	write(t, filepath.Join(state, "opencode.db"), "changed later")
	if _, err := NewPlan(project, f.home, f.stateRoot, f.opencodeFlavor(t)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(db); string(got) != "shared db" {
		t.Errorf("existing database overwritten: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(db), "*.*.*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}

	// Claude Code's state is plain files: nothing per sandbox.
	if p := f.plan(t, project); len(p.Env) != 0 {
		t.Errorf("claude env %q", p.Env)
	}
}

func TestPlanRejects(t *testing.T) {
	f := newFixture(t)
	file := filepath.Join(f.home, "a-file")
	write(t, file, "x")
	for _, dir := range []string{filepath.Join(f.home, "missing"), file} {
		if _, err := NewPlan(dir, f.home, f.stateRoot, f.flavor(t)); err == nil {
			t.Errorf("NewPlan(%s) succeeded", dir)
		}
	}
}

func TestPlanReadOnly(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/project")
	data := filepath.Join(f.home, "git/data")
	other := filepath.Join(f.home, "other")
	for _, d := range []string{project, data, other} {
		os.MkdirAll(d, 0o755)
	}
	write(t, filepath.Join(f.home, "file"), "x")
	p := f.plan(t, project)
	before := len(p.Shares)

	p.AddReadOnly([]string{"../data", "~/other", data, "~/git", "~", "/", "/usr/share", "~/missing", "~/file"}, f.home)
	added := p.Shares[before:]
	if len(added) != 2 {
		t.Fatalf("added %+v, want ../data and ~/other", added)
	}
	for i, want := range []string{data, other} {
		sh := added[i]
		real, _ := filepath.EvalSymlinks(want) // a temp dir can sit behind a symlink (macOS /var)
		if sh.Tag != fmt.Sprintf("ro%d", i) || sh.Guest != guestOf(t, want) || sh.Host != real || !sh.ReadOnly {
			t.Errorf("share %d: %+v, want %s read-only from %s", i, sh, want, real)
		}
	}
	if want := "ISOLAGENT_READ_ONLY=" + guestOf(t, data) + ":" + guestOf(t, other); !slices.Contains(p.Env, want) {
		t.Errorf("env %q, want %s", p.Env, want)
	}
	p.AddReadOnly(nil, f.home) // a second call (the project's after the flavor's) keeps one entry
	if n := len(slices.DeleteFunc(slices.Clone(p.Env), func(e string) bool { return !strings.HasPrefix(e, "ISOLAGENT_READ_ONLY=") })); n != 1 {
		t.Errorf("env %q: want one ISOLAGENT_READ_ONLY", p.Env)
	}
	wantNotes := []string{
		"shared read-only",
		"shared read-only",
		"overlaps " + guestOf(t, data), // the same dir again
		"overlaps " + guestOf(t, data), // a parent of one already shared
		"too much to share",            // the home dir
		"too much to share",            // /
		"would hide the image's /usr",
		"not on this machine", // doesn't exist
		"not a directory",
	}
	if runtime.GOOS == "windows" {
		wantNotes[6] = "not an absolute path with a drive letter" // /usr/share
	}
	if len(p.Notes) != len(wantNotes) {
		t.Fatalf("notes %q", p.Notes)
	}
	for i, w := range wantNotes {
		if !strings.Contains(p.Notes[i], w) {
			t.Errorf("note %d: %q, want it to say %q", i, p.Notes[i], w)
		}
	}
}

// The agent can rewrite /work/.git. A gitdir is shared only when it has a
// worktree's shape and git's back-link in the main repository names this
// worktree; otherwise nothing is shared, so a forged one can't expose home.
func TestPlanForgedWorktree(t *testing.T) {
	f := newFixture(t)
	wt := filepath.Join(f.home, "git/wt")
	other := filepath.Join(f.home, "git/other")
	main := filepath.Join(f.home, "git/main")
	os.MkdirAll(filepath.Join(main, ".git/worktrees/feat"), 0o755)
	write(t, filepath.Join(main, ".git/worktrees/feat/gitdir"), filepath.Join(other, ".git")+"\n") // names another worktree
	write(t, filepath.Join(other, ".git"), "gitdir: x\n")
	os.MkdirAll(filepath.Join(main, ".git/worktrees/nolink"), 0o755)
	for _, gitdir := range []string{
		f.home,                      // the whole home
		"..",                        // a parent of the project
		"/",                         // everything
		filepath.Join(main, ".git"), // a real .git, but not a worktree dir
		filepath.Join(main, ".git/worktrees/nolink"), // worktree shape, no back-link
		filepath.Join(main, ".git/worktrees/feat"),   // back-link names another worktree
	} {
		write(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
		p := f.plan(t, wt)
		for _, sh := range p.Shares {
			if sh.Tag == "gitmain" {
				t.Errorf("gitdir %s: shared %s", gitdir, sh.Host)
			}
		}
		if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "warning") {
			t.Errorf("gitdir %s: notes %q", gitdir, p.Notes)
		}
	}
}

// Launched from home under another spelling (here a symlink; on macOS also
// a different case), the plan still shares ~/sandbox, not the whole home.
func TestPlanHomeAlias(t *testing.T) {
	f := newFixture(t)
	alias := filepath.Join(t.TempDir(), "home-alias")
	testfs.Symlink(t, f.home, alias)
	spellings := []string{alias}
	if upper := strings.ToUpper(f.home); upper != f.home {
		if fi, err := os.Stat(upper); err == nil && fi.IsDir() { // only on a case-insensitive disk
			spellings = append(spellings, upper)
		}
	}
	for _, dir := range spellings {
		p := f.plan(t, dir)
		if p.Shares[0].Host != filepath.Join(f.home, "sandbox") {
			t.Errorf("from %s: /work is %s, want ~/sandbox", dir, p.Shares[0].Host)
		}
	}
}

// A folder above home would share all of it and more: refused.
func TestPlanRefusesHomeAncestor(t *testing.T) {
	f := newFixture(t)
	for _, dir := range []string{filepath.Dir(f.home), "/"} {
		if _, err := NewPlan(dir, f.home, f.stateRoot, f.flavor(t)); err == nil || !strings.Contains(err.Error(), "contains your home folder") {
			t.Errorf("%s: %v", dir, err)
		}
	}
	project := filepath.Join(f.home, "git/p")
	os.MkdirAll(project, 0o755)
	if _, err := NewPlan(project, f.home, f.stateRoot, f.flavor(t)); err != nil {
		t.Errorf("a project under home refused: %v", err)
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"steffe-myproject", "a", "x1-2-y"} {
		if err := CheckName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "My-Project", "a--b", "-a", "a-", "a/b", "../x", "a b", strings.Repeat("a", 65)} {
		if CheckName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Two folders with the same basename get the same default name; --name keeps
// them apart, down to the per-sandbox database.
func TestPlanName(t *testing.T) {
	f := newFixture(t)
	a, b := filepath.Join(f.home, "one/app"), filepath.Join(f.home, "two/app")
	os.MkdirAll(a, 0o755)
	os.MkdirAll(b, 0o755)
	if pa, pb := f.plan(t, a), f.plan(t, b); pa.Name != "claude-sandbox-app" || pb.Name != pa.Name {
		t.Errorf("default names %q and %q", pa.Name, pb.Name)
	}
	p, err := NewPlanWith(b, f.home, f.stateRoot, f.opencodeFlavor(t), Options{Name: "steffe-app"})
	if err != nil || p.Name != "steffe-app" {
		t.Fatalf("%+v %v", p, err)
	}
	if want := "OPENCODE_DB=/home/opencode/.local/share/opencode/instances/steffe-app/opencode.db"; !slices.Contains(p.Env, want) {
		t.Errorf("env %q, want %s", p.Env, want)
	}
	if _, err := NewPlanWith(b, f.home, f.stateRoot, f.flavor(t), Options{Name: "Not/Valid"}); err == nil {
		t.Error("a bad name was accepted")
	}
}

func TestPlanSamePath(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/project")
	os.MkdirAll(project, 0o755)
	p, err := NewPlanWith(project, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.GuestWorkdir != guestOf(t, project) || p.Shares[0] != (Share{Tag: "work", Host: project, Guest: guestOf(t, project)}) {
		t.Errorf("guest workdir %q, share %+v: want the host path's own", p.GuestWorkdir, p.Shares[0])
	}
	if d := f.plan(t, project); d.GuestWorkdir != "/work" || d.Shares[0].Guest != "/work" {
		t.Errorf("without the option: %q, %+v", d.GuestWorkdir, d.Shares[0])
	}
	// The home dir's stand-in, ~/sandbox, is mounted at its own path too.
	if h, err := NewPlanWith(f.home, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true}); err != nil || h.GuestWorkdir != guestOf(t, filepath.Join(f.home, "sandbox")) {
		t.Errorf("home: %+v %v", h, err)
	}
	// A path the image has its own folders at can't be the project's.
	fl := f.flavor(t)
	for _, bad := range []string{"/usr/share", "/etc"} {
		if fi, err := os.Stat(bad); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := NewPlanWith(bad, f.home, f.stateRoot, fl, Options{SamePath: true}); err == nil || !strings.Contains(err.Error(), "would hide the image's") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// Nor one around, or inside, where the agent's state is mounted.
	fl.StateDir = guestOf(t, project) + "/state"
	if _, err := NewPlanWith(project, f.home, f.stateRoot, fl, Options{SamePath: true}); err == nil || !strings.Contains(err.Error(), "agent's state") {
		t.Errorf("overlapping the state dir: %v", err)
	}
}

func TestPlanAddShares(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/project")
	worktrees := filepath.Join(f.home, ".steffe/worktrees/project")
	plugin := filepath.Join(f.home, "git/steffe/plugin")
	otherGit := filepath.Join(f.home, "git/other/.git")
	for _, d := range []string{filepath.Join(project, ".git"), worktrees, plugin, otherGit} {
		os.MkdirAll(d, 0o755)
	}
	real := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }

	// As Steffe starts it: the project at its own path, a folder for worktrees,
	// the project's .git (inside the project, so already there), a plugin read-only.
	p, err := NewPlanWith(project, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true})
	if err != nil {
		t.Fatal(err)
	}
	before := len(p.Shares)
	if err := p.AddShares([]string{worktrees}, []string{plugin}, []string{filepath.Join(project, ".git"), otherGit}, f.home); err != nil {
		t.Fatal(err)
	}
	want := []Share{
		{Tag: "rw0", Host: real(worktrees), Guest: guestOf(t, worktrees)},
		{Tag: "gitdir0", Host: real(otherGit), Guest: guestOf(t, otherGit)},
		{Tag: "ro0", Host: real(plugin), Guest: guestOf(t, plugin), ReadOnly: true},
	}
	if got := p.Shares[before:]; !slices.Equal(got, want) {
		t.Errorf("added %+v\nwant  %+v", got, want)
	}
	if !slices.ContainsFunc(p.Notes, func(n string) bool { return strings.Contains(n, "already shared, inside "+guestOf(t, project)) }) {
		t.Errorf("notes %q: want the project's own .git noted as covered", p.Notes)
	}
	if want := "ISOLAGENT_READ_ONLY=" + guestOf(t, plugin); !slices.Contains(p.Env, want) {
		t.Errorf("env %q, want %s", p.Env, want)
	}
	// A settings file's read_only that overlaps a flag's share is the one skipped.
	p.AddReadOnly([]string{worktrees, "~/git/steffe"}, f.home)
	if len(p.Shares) != before+3 {
		t.Errorf("read_only over a flag's share was added: %+v", p.Shares[before:])
	}

	// Without --same-path the project is at /work, so its .git is a share of its own.
	q := f.plan(t, project)
	if err := q.AddShares(nil, nil, []string{filepath.Join(project, ".git")}, f.home); err != nil {
		t.Fatal(err)
	}
	if last := q.Shares[len(q.Shares)-1]; last.Guest != guestOf(t, filepath.Join(project, ".git")) || last.ReadOnly {
		t.Errorf("--git-dir at /work: %+v", last)
	}

	// The same folder twice is one share, however its path resolves.
	d, err := NewPlanWith(project, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true})
	if err != nil {
		t.Fatal(err)
	}
	before = len(d.Shares)
	if err := d.AddShares([]string{worktrees, worktrees}, nil, nil, f.home); err != nil || len(d.Shares) != before+1 {
		t.Errorf("the same share twice: %v, %+v", err, d.Shares[before:])
	}

	// What can't be shared is an error for a flag, not a note.
	for _, tt := range []struct {
		rw, ro []string
		want   string
	}{
		{[]string{filepath.Join(f.home, "missing")}, nil, "--share " + filepath.Join(f.home, "missing") + ": not on this machine"},
		{[]string{f.home}, nil, "too much to share"},
		{nil, []string{"/usr/share"}, "would hide the image's /usr"},
		{[]string{filepath.Join(f.home, ".steffe")}, []string{worktrees}, "--read-only " + worktrees + ": overlaps"},
		// Read-only inside the read-write project isn't "already shared": it would have to be a mount of its own.
		{nil, []string{filepath.Join(project, ".git")}, "overlaps " + guestOf(t, project)},
	} {
		r, err := NewPlanWith(project, f.home, f.stateRoot, f.flavor(t), Options{SamePath: true})
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" && slices.Contains(tt.ro, "/usr/share") {
			continue // a Windows path never maps onto the image's folders
		}
		if err := r.AddShares(tt.rw, tt.ro, nil, f.home); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("share %q read-only %q: %v, want %q", tt.rw, tt.ro, err, tt.want)
		}
	}
}

func TestWritableShare(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git/project")
	shared := filepath.Join(f.home, "shared")
	readOnly := filepath.Join(f.home, "docs")
	outside := filepath.Join(f.home, ".config/isolagent")
	for _, d := range []string{project, shared, readOnly, outside} {
		os.MkdirAll(d, 0o755)
	}
	write(t, filepath.Join(project, "isolagent.toml"), "")
	write(t, filepath.Join(shared, "isolagent.toml"), "")
	write(t, filepath.Join(readOnly, "isolagent.toml"), "")
	write(t, filepath.Join(outside, "config.toml"), "")
	// A link outside every share to a file inside one, and a project reached through a link.
	testfs.Symlink(t, filepath.Join(project, "isolagent.toml"), filepath.Join(outside, "linked.toml"))
	testfs.Symlink(t, project, filepath.Join(f.home, "project-link"))

	p := f.plan(t, filepath.Join(f.home, "project-link"))
	if err := p.AddShares([]string{shared}, []string{readOnly}, nil, f.home); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, want string }{
		{filepath.Join(project, "isolagent.toml"), filepath.Join(f.home, "project-link")},
		{filepath.Join(shared, "isolagent.toml"), shared},
		{filepath.Join(outside, "linked.toml"), filepath.Join(f.home, "project-link")},
		{filepath.Join(readOnly, "isolagent.toml"), ""},
		{filepath.Join(outside, "config.toml"), ""},
		{"", ""},
	} {
		if got := p.WritableShare(c.path); resolved(got) != resolved(c.want) {
			t.Errorf("WritableShare(%s) = %q, want %q", c.path, got, c.want)
		}
	}
}

// #15: the state folder is the guest's to write, so a symlink planted there
// must not make the database migration read or write host files outside it.
func TestInstanceDBStaysInStateFolder(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("dummy-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The normal migration works. First, as the symlink cases skip where
	// symlinks can't be made.
	state := t.TempDir()
	os.WriteFile(filepath.Join(state, "opencode.db"), []byte("old sessions"), 0o600)
	os.WriteFile(filepath.Join(state, "opencode.db-wal"), []byte("old log"), 0o600)
	if err := instanceDB(state, "opencode.db", "instances/x/opencode.db"); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"opencode.db": "old sessions", "opencode.db-wal": "old log"} {
		if data, err := os.ReadFile(filepath.Join(state, "instances", "x", f)); err != nil || string(data) != want {
			t.Errorf("%s: %q, %v", f, data, err)
		}
	}

	// The flavor-wide database is a link to a host file, the sandbox's own a dangling link.
	state = t.TempDir()
	os.MkdirAll(filepath.Join(state, "instances", "x"), 0o700)
	testfs.Symlink(t, secret, filepath.Join(state, "opencode.db"))
	testfs.Symlink(t, "/nonexistent", filepath.Join(state, "instances", "x", "opencode.db"))
	_ = instanceDB(state, "opencode.db", "instances/x/opencode.db")
	if data, _ := os.ReadFile(filepath.Join(state, "instances", "x", "opencode.db")); strings.Contains(string(data), "dummy-secret") {
		t.Error("a host file outside the state folder was copied into it")
	}

	// The sandbox's folder is a link to a host folder.
	state = t.TempDir()
	os.MkdirAll(filepath.Join(state, "instances"), 0o700)
	os.WriteFile(filepath.Join(state, "opencode.db"), []byte("old sessions"), 0o600)
	testfs.Symlink(t, outside, filepath.Join(state, "instances", "x"))
	_ = instanceDB(state, "opencode.db", "instances/x/opencode.db")
	if _, err := os.Stat(filepath.Join(outside, "opencode.db")); err == nil {
		t.Error("the migration wrote into a host folder outside the state folder")
	}
}

// #16: the project is the guest's to write, so a read_only folder in it that
// the guest swapped for a symlink must not share the host folder it points to.
func TestReadOnlyRefusesSymlinkOutOfProject(t *testing.T) {
	f := newFixture(t)
	project := filepath.Join(f.home, "git", "p")
	secret := filepath.Join(f.home, ".ssh")
	write(t, filepath.Join(secret, "id_ed25519"), "dummy key")
	os.MkdirAll(filepath.Join(project, "docs"), 0o755)
	testfs.Symlink(t, secret, filepath.Join(project, "ro"))
	testfs.Symlink(t, filepath.Join(project, "docs"), filepath.Join(project, "inside")) // stays in the project: fine
	p := f.plan(t, project)
	p.AddReadOnly([]string{"ro", "inside"}, f.home)
	for _, sh := range p.Shares {
		if withinHost(sh.Host, secret) {
			t.Errorf("shared %s (as %s) through a symlink in the project", sh.Host, sh.Guest)
		}
	}
	if !slices.ContainsFunc(p.Notes, func(n string) bool { return strings.HasPrefix(n, "read_only ro: leads out of") }) {
		t.Errorf("notes %q", p.Notes)
	}
	if !slices.ContainsFunc(p.Shares, func(sh Share) bool { return sh.ReadOnly && sh.Guest == guestOf(t, filepath.Join(project, "inside")) }) {
		t.Errorf("a symlink that stays in the project was refused: %s", shares(p))
	}
}

// unixModes says whether files have Unix permission bits; Windows has ACLs.
const unixModes = runtime.GOOS != "windows"

// guestOf is where the host folder appears in the guest (see guestPath): the
// path itself, or /c/... on Windows.
func guestOf(t *testing.T, host string) string {
	t.Helper()
	g, err := guestPath(host)
	if err != nil {
		t.Fatal(err)
	}
	return g
}
