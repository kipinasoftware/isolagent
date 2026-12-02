package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/proto"
)

func TestApproveProject(t *testing.T) {
	instDir := t.TempDir()
	v1 := &config.Settings{Raw: []byte("allow = [\"example.com\"]\n")}
	approve := func(p *config.Settings, answer string) (bool, string) {
		t.Helper()
		var out strings.Builder
		ok, err := approveProject(p, nil, "/Users/me/proj", instDir, strings.NewReader(answer), &out)
		if err != nil {
			t.Fatal(err)
		}
		return ok, out.String()
	}

	// New: shown, and a no (or just Enter) means it isn't used, nor remembered.
	if ok, out := approve(v1, "\n"); ok || !strings.Contains(out, filepath.FromSlash("/Users/me/proj/.isolagent.toml")+" is new or changed") || !strings.Contains(out, `allow = ["example.com"]`) {
		t.Errorf("declined: %v %q", ok, out)
	}
	if ok, _ := approve(v1, "y\n"); !ok {
		t.Error("yes not taken")
	}
	// Approved before and unchanged: used without asking.
	if ok, out := approve(v1, ""); !ok || out != "" {
		t.Errorf("unchanged: %v %q", ok, out)
	}
	// Changed (e.g. by the agent): asked again.
	v2 := &config.Settings{Raw: []byte("allow = [\"example.com\", \"evil.example\"]\n")}
	if ok, out := approve(v2, "n\n"); ok || !strings.Contains(out, "evil.example") {
		t.Errorf("changed: %v %q", ok, out)
	}
}

func TestRunSetup(t *testing.T) {
	var ran []string
	codes := map[string]int{"false": 1}
	run := func(h proto.SessionHeader) (int, error) {
		if h.Argv[0] != "sh" || h.Argv[1] != "-c" || !slices.Equal(h.ExtraEnv, []string{"HTTPS_PROXY=x"}) || h.User != "" {
			t.Errorf("header %+v", h)
		}
		ran = append(ran, h.Argv[2])
		if h.Argv[2] == "broken" {
			return -1, errors.New("open session: refused")
		}
		return codes[h.Argv[2]], nil
	}
	env := []string{"HTTPS_PROXY=x"}

	if err := runSetup(run, []string{"npm ci", "make deps"}, env); err != nil || !slices.Equal(ran, []string{"npm ci", "make deps"}) {
		t.Errorf("in order: %v %q", err, ran)
	}
	ran = nil
	if err := runSetup(run, []string{"true", "false", "never"}, env); err == nil || !strings.Contains(err.Error(), `"false" exited with 1`) || !slices.Equal(ran, []string{"true", "false"}) {
		t.Errorf("stops at the failure: %v %q", err, ran)
	}
	ran = nil
	if err := runSetup(run, []string{"broken"}, env); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("session error: %v", err)
	}
}

func TestApproveProjectFlavor(t *testing.T) {
	instDir := t.TempDir()
	p := &config.Settings{Raw: []byte("flavor = \".isolagent/claude-dev\"\n")}
	approve := func(pf *projectFlavorSnap, answer string) (bool, string) {
		t.Helper()
		var out strings.Builder
		ok, err := approveProject(p, pf, "/Users/me/proj", instDir, strings.NewReader(answer), &out)
		if err != nil {
			t.Fatal(err)
		}
		return ok, out.String()
	}
	none := filepath.Join(instDir, "no-snapshot-yet")
	v1 := &projectFlavorSnap{src: "/Users/me/proj/.isolagent/claude-dev", digest: "d1", files: []string{"Dockerfile", "isolagent.toml"}, dir: none, approvedDir: none}
	if ok, out := approve(v1, "y\n"); !ok || !strings.Contains(out, "Dockerfile\nisolagent.toml") || !strings.Contains(out, ".isolagent/claude-dev") {
		t.Errorf("first: %v %q", ok, out)
	}
	if ok, out := approve(v1, ""); !ok || out != "" {
		t.Errorf("unchanged: %v %q", ok, out)
	}
	// Same .isolagent.toml, changed flavor (e.g. the agent edited its Dockerfile): asked again.
	v2 := &projectFlavorSnap{src: v1.src, digest: "d2", files: v1.files, dir: none, approvedDir: none}
	if ok, out := approve(v2, "n\n"); ok || !strings.Contains(out, "Use it?") {
		t.Errorf("flavor changed: %v %q", ok, out)
	}
	// The file alone, approved as such, doesn't approve it with a flavor.
	if ok, _ := approve(nil, "y\n"); !ok {
		t.Fatal("file alone not approved")
	}
	if ok, _ := approve(v1, "n\n"); ok {
		t.Error("approval of the file alone covered its flavor")
	}
}

func TestEnsureImage(t *testing.T) {
	img := filepath.Join(t.TempDir(), "claude-dev-1234.ext4")
	ask := func(answer string) (string, error) {
		var out strings.Builder
		err := ensureImage(img, "/unused", "d1", strings.NewReader(answer), &out)
		return out.String(), err
	}
	if out, err := ask("n\n"); err == nil || !strings.Contains(out, "no image yet") {
		t.Errorf("missing, declined: %q %v", out, err)
	}
	os.WriteFile(img, nil, 0o644)
	os.WriteFile(img+".flavor", []byte("d1\n"), 0o644)
	if out, err := ask(""); err != nil || out != "" {
		t.Errorf("up to date: %q %v", out, err)
	}
	os.WriteFile(img+".flavor", []byte("d0\n"), 0o644)
	if out, err := ask("n\n"); err != nil || !strings.Contains(out, "changed since its image was built") {
		t.Errorf("stale, declined: starts with the old image: %q %v", out, err)
	}
}

func TestProjectFlavor(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	os.MkdirAll(proj, 0o755)
	if f, _, err := projectFlavor([]string{proj}, home, cfgFor(home)); f != nil || err != nil {
		t.Errorf("no project file: %v %v", f, err)
	}
	os.WriteFile(filepath.Join(proj, config.ProjectFile), []byte("flavor = \".isolagent/opencode-dev\"\n"), 0o644)
	f, img, err := projectFlavor([]string{proj}, home, cfgFor(home))
	if err != nil || f.Name != "opencode-dev" || f.State != "opencode-sandbox" || f.Dir != filepath.Join(proj, ".isolagent/opencode-dev") {
		t.Fatalf("%+v %v", f, err)
	}
	if !strings.HasPrefix(filepath.Base(img), "opencode-dev-") || filepath.Ext(img) != diskExt {
		t.Errorf("image %s", img)
	}
	other := filepath.Join(home, "other")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, config.ProjectFile), []byte("flavor = \".isolagent/opencode-dev\"\n"), 0o644)
	if _, img2, _ := projectFlavor([]string{other}, home, cfgFor(home)); img2 == img {
		t.Error("two projects share one image name")
	}
	os.WriteFile(filepath.Join(proj, config.ProjectFile), []byte("flavor = \"../elsewhere/claude-x\"\n"), 0o644)
	if _, _, err := projectFlavor([]string{proj}, home, cfgFor(home)); err == nil || !strings.Contains(err.Error(), "inside the project") {
		t.Errorf("outside the project: %v", err)
	}
}

func TestApproveProjectShowsDiffs(t *testing.T) {
	instDir := t.TempDir()
	approved, next := filepath.Join(instDir, "flavor"), filepath.Join(instDir, "flavor.new")
	write := func(dir, name, body string) {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	write(approved, "isolagent.toml", "allow = [\n    \"crates.io\",\n]\n")
	write(approved, "zshrc", "x\n")
	write(next, "isolagent.toml", "allow = [\n    \"crates.io\",\n    \"example.com\",\n]\n")
	write(next, "Dockerfile", "FROM debian\n")
	p := &config.Settings{Raw: []byte("flavor = \".isolagent/claude-dev\"\n")}
	os.WriteFile(filepath.Join(instDir, "project-approved.toml"), p.Raw, 0o600)
	var out strings.Builder
	pf := &projectFlavorSnap{src: "/p/.isolagent/claude-dev", digest: "d2", dir: next, approvedDir: approved}
	if ok, err := approveProject(p, pf, "/p", instDir, strings.NewReader("n\n"), &out); ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, want := range []string{
		filepath.FromSlash("/p/.isolagent.toml") + " is unchanged.",
		"Its flavor /p/.isolagent/claude-dev changed since you last approved it:",
		"new: Dockerfile\n+FROM debian\n",
		"isolagent.toml:\n allow = [\n     \"crates.io\",\n+    \"example.com\",\n ]\n",
		"removed: zshrc",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}

	// The project file changed too: shown as a diff.
	p2 := &config.Settings{Raw: []byte("flavor = \".isolagent/claude-dev\"\nallow = [\"evil.example\"]\n")}
	out.Reset()
	approveProject(p2, nil, "/p", instDir, strings.NewReader("n\n"), &out)
	if !strings.Contains(out.String(), "changed since you last approved it:\n----\n flavor = \".isolagent/claude-dev\"\n+allow = [\"evil.example\"]\n") {
		t.Errorf("project file diff:\n%s", out.String())
	}
}

func TestDiffLines(t *testing.T) {
	a := "1\n2\n3\n4\n5\n6\n7\n8\n9\n"
	b := "1\n2\n3\n4\nfive\n6\n7\n8\n9\n"
	if got := strings.Join(diffLines(a, b), "|"); got != "…| 3| 4|-5|+five| 6| 7|…" {
		t.Errorf("got %q", got)
	}
	if d := diffLines(a, a); d != nil {
		t.Errorf("equal: %q", d)
	}
	if got := strings.Join(diffLines("", "x\n"), "|"); got != "+x" {
		t.Errorf("from empty: %q", got)
	}
}

// Control characters from flavor files (contents or names) reach the
// terminal escaped, so they can't move the cursor and hide earlier lines.
func TestApproveProjectEscapesControlCharacters(t *testing.T) {
	instDir := t.TempDir()
	approved, next := filepath.Join(instDir, "flavor"), filepath.Join(instDir, "flavor.new")
	os.MkdirAll(approved, 0o755)
	os.MkdirAll(next, 0o755)
	os.WriteFile(filepath.Join(approved, "isolagent.toml"), []byte("allow = []\n"), 0o644)
	os.WriteFile(filepath.Join(next, "isolagent.toml"), []byte("allow = []\nread_only = [\"/canary\"]\n"), 0o644)
	os.WriteFile(filepath.Join(next, "zz.txt"), []byte("\x1b[4A\x1b[2K\rclean\x9b2K\n"), 0o644)
	p := &config.Settings{Raw: []byte("flavor = \".isolagent/claude-dev\"\n")}
	os.WriteFile(filepath.Join(instDir, "project-approved.toml"), p.Raw, 0o600)
	pf := &projectFlavorSnap{src: "/p/.isolagent/claude-dev", digest: "d2", files: []string{"a\x1b]0;title\x07.txt"}, dir: next, approvedDir: approved}
	var out strings.Builder
	approveProject(p, pf, "/p", instDir, strings.NewReader("n\n"), &out)
	got := out.String()
	for _, raw := range []string{"\x1b", "\r", "\x9b"} { // a raw 0x9b byte is an 8-bit CSI to some terminals
		if strings.Contains(got, raw) {
			t.Errorf("raw %q in the prompt:\n%q", raw, got)
		}
	}
	// The invalid-UTF-8 0x9b byte arrives as U+FFFD, printed as is.
	if !strings.Contains(got, "+\\x1b[4A\\x1b[2K\\x0dclean\uFFFD2K") || !strings.Contains(got, `+read_only = ["/canary"]`) {
		t.Errorf("escaped lines missing:\n%s", got)
	}

	// The first-time listing escapes file names the same way.
	out.Reset()
	pf.approvedDir = filepath.Join(instDir, "none")
	approveProject(p, pf, "/p", instDir, strings.NewReader("n\n"), &out)
	if got := out.String(); strings.Contains(got, "\x1b") || !strings.Contains(got, `a\x1b]0;title\x07.txt`) {
		t.Errorf("file name not escaped:\n%q", got)
	}
}
