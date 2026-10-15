package instance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
