package instance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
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
	if fi, err := os.Stat(state); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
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
			if len(p.Shares) != 3 || p.Shares[1] != (Share{Tag: "gitmain", Host: mainGit, Guest: mainGit}) {
				t.Errorf("shares: %s", shares(p))
			}
			if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "git worktree") {
				t.Errorf("notes %q", p.Notes)
			}
		})
	}
}

func TestPlanBrokenWorktree(t *testing.T) {
	f := newFixture(t)
	wt := filepath.Join(f.home, "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: /nowhere/.git/worktrees/feat\n")
	p := f.plan(t, wt)
	if len(p.Shares) != 2 {
		t.Errorf("shares: %s; want no gitmain", shares(p))
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "warning") || !strings.Contains(p.Notes[0], "/nowhere") {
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
	if len(p.Shares) != 3 || p.Shares[1].Tag != "gitmain" || p.Shares[1].Host != mainGit || p.Shares[1].Guest != mainGit {
		t.Errorf("shares: %s; want gitmain %s", shares(p), mainGit)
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
	if fi, err := os.Stat(filepath.Dir(db)); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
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
	if fi, _ := os.Stat(db); fi.Mode().Perm() != 0o600 {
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
		if sh.Tag != fmt.Sprintf("ro%d", i) || sh.Guest != want || sh.Host != real || !sh.ReadOnly {
			t.Errorf("share %d: %+v, want %s read-only from %s", i, sh, want, real)
		}
	}
	if want := "ISOLAGENT_READ_ONLY=" + data + ":" + other; !slices.Contains(p.Env, want) {
		t.Errorf("env %q, want %s", p.Env, want)
	}
	p.AddReadOnly(nil, f.home) // a second call (the project's after the flavor's) keeps one entry
	if n := len(slices.DeleteFunc(slices.Clone(p.Env), func(e string) bool { return !strings.HasPrefix(e, "ISOLAGENT_READ_ONLY=") })); n != 1 {
		t.Errorf("env %q: want one ISOLAGENT_READ_ONLY", p.Env)
	}
	wantNotes := []string{
		"shared read-only",
		"shared read-only",
		"overlaps " + data,  // the same dir again
		"overlaps " + data,  // a parent of one already shared
		"too much to share", // the home dir
		"too much to share", // /
		"would hide the image's /usr",
		"not on this machine", // doesn't exist
		"not a directory",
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
	if err := os.Symlink(f.home, alias); err != nil {
		t.Fatal(err)
	}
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
