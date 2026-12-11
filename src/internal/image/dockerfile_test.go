package image

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/config"
)

func parseString(t *testing.T, s string) []Instruction {
	t.Helper()
	ins, err := Parse(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return ins
}

func parseFile(t *testing.T, path string) []Instruction {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ins, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return ins
}

func cmds(ins []Instruction) string {
	var names []string
	for _, in := range ins {
		names = append(names, in.Cmd)
	}
	return strings.Join(names, " ")
}

// find returns the first instruction with this Cmd whose first arg contains substr.
func find(t *testing.T, ins []Instruction, cmd, substr string) Instruction {
	t.Helper()
	for _, in := range ins {
		if in.Cmd == cmd && len(in.Args) > 0 && strings.Contains(in.Args[0], substr) {
			return in
		}
	}
	t.Fatalf("no %s containing %q", cmd, substr)
	return Instruction{}
}

func TestParseClaudeDockerfile(t *testing.T) {
	ins := parseFile(t, "testdata/claude.Dockerfile")

	want := "FROM RUN RUN ENV RUN RUN RUN RUN RUN ENV ARG RUN ENV RUN USER WORKDIR " +
		"RUN RUN RUN RUN RUN COPY RUN ENV ENV COPY COPY COPY WORKDIR ENTRYPOINT CMD"
	if got := cmds(ins); got != want {
		t.Fatalf("instructions:\n got  %s\n want %s", got, want)
	}

	if ins[0].Args[0] != "debian:bookworm-slim" || ins[0].Line != 4 {
		t.Errorf("FROM = %+v", ins[0])
	}

	// A multi-line RUN becomes one command: continuations joined, no newlines,
	// and $(...) left for the shell.
	apt := find(t, ins, "RUN", "apt-get update && apt-get install")
	if strings.Contains(apt.Args[0], "\n") || strings.Contains(apt.Args[0], `\`) {
		t.Errorf("RUN still contains a newline or backslash: %q", apt.Args[0])
	}
	if !strings.HasSuffix(apt.Args[0], "&& ln -s /usr/bin/batcat /usr/local/bin/bat") || apt.Line != 6 {
		t.Errorf("apt RUN (line %d) = %q", apt.Line, apt.Args[0])
	}
	gh := find(t, ins, "RUN", "githubcli-archive-keyring")
	if !strings.Contains(gh.Args[0], "arch=$(dpkg --print-architecture)") {
		t.Errorf("gh RUN lost its $(...) for the shell: %q", gh.Args[0])
	}
	ponytail := find(t, ins, "RUN", "git clone --depth 1 --branch")
	if !strings.Contains(ponytail.Args[0], `"${PONYTAIL_VERSION}"`) {
		t.Errorf("RUN must keep ${...} for the shell: %q", ponytail.Args[0])
	}

	if lang := find(t, ins, "ENV", "LANG="); !slices.Equal(lang.Args, []string{"LANG=C.UTF-8", "LC_ALL=C.UTF-8"}) {
		t.Errorf("ENV LANG = %q", lang.Args)
	}
	if path := find(t, ins, "ENV", "PATH="); !slices.Equal(path.Args, []string{`PATH="/home/claude/.local/bin:${PATH}"`}) {
		t.Errorf("ENV PATH = %q, want the raw quoted word", path.Args)
	}
	if arg := find(t, ins, "ARG", "PONYTAIL"); !slices.Equal(arg.Args, []string{"PONYTAIL_VERSION=v4.13.0"}) {
		t.Errorf("ARG = %q", arg.Args)
	}

	zshrc := find(t, ins, "COPY", "zshrc")
	if zshrc.Chown != "claude:claude" || zshrc.Chmod != "" || !slices.Equal(zshrc.Args, []string{"zshrc", "/home/claude/.zshrc"}) {
		t.Errorf("COPY zshrc = %+v", zshrc)
	}
	entry := find(t, ins, "COPY", "entrypoint.sh")
	if entry.Chmod != "755" || entry.Chown != "" {
		t.Errorf("COPY entrypoint = %+v", entry)
	}

	last := ins[len(ins)-3:]
	if last[0].Args[0] != "/work" || !slices.Equal(last[1].Args, []string{"/usr/local/bin/entrypoint.sh"}) || !slices.Equal(last[2].Args, []string{"zsh"}) {
		t.Errorf("WORKDIR/ENTRYPOINT/CMD = %+v", last)
	}
}

func TestParseOpencodeDockerfile(t *testing.T) {
	ins := parseFile(t, "testdata/opencode.Dockerfile")
	want := "FROM RUN RUN ENV RUN RUN RUN RUN RUN ENV ARG RUN RUN USER WORKDIR " +
		"RUN RUN RUN RUN RUN COPY RUN ENV COPY COPY COPY WORKDIR ENTRYPOINT CMD"
	if got := cmds(ins); got != want {
		t.Fatalf("instructions:\n got  %s\n want %s", got, want)
	}
	// The installer line uses %{...}, $(...) and a pipe: it must reach the shell untouched.
	oc := find(t, ins, "RUN", "url_effective")
	if !strings.Contains(oc.Args[0], `-w '%{url_effective}'`) || !strings.Contains(oc.Args[0], `bash -s -- --version "$ver"`) {
		t.Errorf("opencode RUN = %q", oc.Args[0])
	}
}

// The example flavors in the repo must stay buildable.
func TestParseExampleDockerfiles(t *testing.T) {
	parseFile(t, "../../../examples/claude-sandbox/Dockerfile")
	parseFile(t, "../../../examples/opencode-sandbox/Dockerfile")
	parseFile(t, "../../../examples/agy-sandbox/Dockerfile")
	parseFile(t, "../../../examples/pi-sandbox/Dockerfile")
}

// The fixtures in testdata are fixed examples. If you have a config, parse
// the Dockerfiles in your flavors_dir too: an edit there that uses an
// unsupported feature fails here instead of in a build.
func TestParseLiveDockerfiles(t *testing.T) {
	home, _ := os.UserHomeDir()
	c, err := config.Load(config.Path(home), home)
	if err != nil {
		t.Skipf("no usable config: %v", err)
	}
	for _, flavor := range []string{"claude-sandbox", "opencode-sandbox"} {
		path := filepath.Join(c.FlavorsDir, flavor, "Dockerfile")
		if _, err := os.Stat(path); err != nil {
			t.Logf("skipping %s: %v", path, err)
			continue
		}
		parseFile(t, path)
	}
}

func TestParseSyntax(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []Instruction
	}{
		{
			"continuation joins lines and keeps indentation",
			"FROM x\nRUN a \\\n    && b",
			[]Instruction{{Line: 1, Cmd: "FROM", Args: []string{"x"}}, {Line: 2, Cmd: "RUN", Args: []string{"a     && b"}}},
		},
		{
			"comments and blank lines inside a continuation are dropped",
			"FROM x\nRUN a \\\n# note\n\n  b",
			[]Instruction{{Line: 1, Cmd: "FROM", Args: []string{"x"}}, {Line: 2, Cmd: "RUN", Args: []string{"a   b"}}},
		},
		{
			"spaces after the backslash still continue",
			"FROM x\nRUN a \\  \n b",
			[]Instruction{{Line: 1, Cmd: "FROM", Args: []string{"x"}}, {Line: 2, Cmd: "RUN", Args: []string{"a  b"}}},
		},
		{
			"lower-case names, tabs, comments and blank lines",
			"# header\n\nfrom\tx\nenv A=1\tB=\"two words\"\n",
			[]Instruction{{Line: 3, Cmd: "FROM", Args: []string{"x"}}, {Line: 4, Cmd: "ENV", Args: []string{"A=1", `B="two words"`}}},
		},
		{
			"a directive after line 1 is just a comment",
			"# hello\n# escape=`\nFROM x",
			[]Instruction{{Line: 3, Cmd: "FROM", Args: []string{"x"}}},
		},
		{
			"COPY with both flags",
			"FROM x\nCOPY --chown=u:g --chmod=0644 a /b",
			[]Instruction{{Line: 1, Cmd: "FROM", Args: []string{"x"}}, {Line: 2, Cmd: "COPY", Args: []string{"a", "/b"}, Chown: "u:g", Chmod: "0644"}},
		},
		{
			"ARG without default, empty CMD list",
			"FROM x\nARG V\nCMD []",
			[]Instruction{{Line: 1, Cmd: "FROM", Args: []string{"x"}}, {Line: 2, Cmd: "ARG", Args: []string{"V"}}, {Line: 3, Cmd: "CMD", Args: []string{}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseString(t, tt.file)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d instructions %+v, want %+v", len(got), got, tt.want)
			}
			for i := range got {
				g, w := got[i], tt.want[i]
				if g.Line != w.Line || g.Cmd != w.Cmd || !slices.Equal(g.Args, w.Args) || g.Chown != w.Chown || g.Chmod != w.Chmod {
					t.Errorf("instruction %d:\n got  %+v\n want %+v", i, g, w)
				}
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		file string
		want string // must appear in the error, including the line number
	}{
		{"empty file", "# nothing\n", "no FROM"},
		{"ARG before FROM", "ARG V=1\nFROM x", "line 1: the first instruction must be FROM"},
		{"second FROM", "FROM x\nRUN a\nFROM y", "line 3: only one FROM"},
		{"FROM AS", "FROM x AS build", "line 1: FROM takes exactly one word"},
		{"FROM --platform", "FROM --platform=linux/arm64 x", "line 1: FROM takes exactly one word"},
		{"unsupported ADD", "FROM x\nADD a /b", "line 2: unsupported instruction ADD"},
		{"unknown instruction", "FROM x\nFOO bar", "line 2: unsupported instruction FOO"},
		{"RUN exec form", "FROM x\nRUN [\"ls\"]", "line 2: RUN supports only the plain shell form"},
		{"RUN --mount", "FROM x\nRUN --mount=type=cache,target=/c ls", "line 2: RUN supports only the plain shell form"},
		{"CMD shell form", "FROM x\nCMD zsh", "line 2: CMD supports only the JSON list form"},
		{"ENTRYPOINT bad JSON", "FROM x\nENTRYPOINT [\"a\",]", "line 2: ENTRYPOINT supports only the JSON list form"},
		{"ENV legacy form", "FROM x\nENV A b", "line 2: ENV supports only the KEY=value form"},
		{"COPY --from", "FROM x\nCOPY --from=build /a /b", "line 2: COPY supports only --chown and --chmod"},
		{"COPY two sources", "FROM x\nCOPY a b /c/", "line 2: COPY supports exactly one source and one destination"},
		{"COPY JSON form", "FROM x\nCOPY [\"a\", \"/b\"]", "line 2: COPY supports exactly one source and one destination"},
		{"USER two words", "FROM x\nUSER a b", "line 2: USER takes exactly one word"},
		{"unterminated quote", "FROM x\nENV A=\"oops", "line 2: unterminated \" quote"},
		{"escape directive", "# escape=`\nFROM x", "line 1: parser directives are not supported"},
		{"syntax directive", "#syntax=docker/dockerfile:1\nFROM x", "line 1: parser directives are not supported"},
		{"ends inside a continuation", "FROM x\nRUN a \\", "line 2: file ends inside a line continuation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tt.file))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestExpand(t *testing.T) {
	vars := map[string]string{"A": "aa", "B": "b b", "PATH": "/usr/bin:/bin", "A1": "a-one"}
	tests := []struct{ word, want string }{
		{"plain", "plain"},
		{"$A", "aa"},
		{"${A}", "aa"},
		{"x${A}y", "xaay"},
		{"$A$B", "aab b"},
		{"$Ax", ""}, // the name is Ax, which is unset
		{"$A1", "a-one"},
		{"$UNSET-z", "-z"},
		{`"$A"`, "aa"},
		{`"a b"`, "a b"},
		{`'$A'`, "$A"},
		{`'a\b'`, `a\b`},
		{`\$A`, "$A"},
		{`"\$A"`, "$A"},
		{`"\x"`, `\x`},
		{`\x`, "x"},
		{`pre"$A"'$A'`, "preaa$A"},
		{"cost$", "cost$"},
		{"$ x", "$ x"},
		{`"/home/claude/.local/bin:${PATH}"`, "/home/claude/.local/bin:/usr/bin:/bin"},
		{"claude:claude", "claude:claude"},
		{"", ""},
	}
	for _, tt := range tests {
		got, err := Expand(tt.word, vars)
		if err != nil || got != tt.want {
			t.Errorf("Expand(%s) = %q, %v; want %q", tt.word, got, err, tt.want)
		}
	}
}

func TestExpandRejects(t *testing.T) {
	for _, word := range []string{"${A:-x}", "${A-x}", "${#A}", "${}", "${A", `"open`, "'open", "${1}"} {
		if got, err := Expand(word, nil); err == nil {
			t.Errorf("Expand(%s) = %q, want an error", word, got)
		}
	}
}

// Every word the real Dockerfiles hand to Expand must expand without error.
func TestExpandRealDockerfiles(t *testing.T) {
	vars := map[string]string{"PATH": "/usr/bin:/bin"}
	for _, file := range []string{"testdata/claude.Dockerfile", "testdata/opencode.Dockerfile"} {
		for _, in := range parseFile(t, file) {
			if in.Cmd == "RUN" || in.Cmd == "CMD" || in.Cmd == "ENTRYPOINT" {
				continue // never expanded by us
			}
			for _, w := range append(in.Args, in.Chown, in.Chmod) {
				if _, err := Expand(w, vars); err != nil {
					t.Errorf("%s line %d: %v", file, in.Line, err)
				}
			}
		}
	}
}
