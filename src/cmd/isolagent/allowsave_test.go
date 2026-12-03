package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/testfs"
)

func TestInsertAllow(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"no file", "", "allow = [\"a.com\", \".b.org\"]\n"},
		{"no key", "setup = [\"npm ci\"]", "setup = [\"npm ci\"]\nallow = [\"a.com\", \".b.org\"]\n"},
		{"empty", "allow = []\n", "allow = [\"a.com\", \".b.org\"]\n"},
		{"one line", "allow = [\"x.com\"] # keep\n", "allow = [\"x.com\", \"a.com\", \".b.org\"] # keep\n"},
		{"trailing comma", "allow = [\"x.com\",]\n", "allow = [\"x.com\", \"a.com\", \".b.org\"]\n"},
		{"multi-line", "allow = [\n    \"x.com\",  # why ]\n    \"y.com\" # last\n]\nsetup = []\n",
			"allow = [\n    \"x.com\",  # why ]\n    \"y.com\", # last\n    \"a.com\",\n    \".b.org\",\n]\nsetup = []\n"},
		{"commented-out key", "# allow = [\"z.com\"]\nallow = ['x.com']\n", "# allow = [\"z.com\"]\nallow = ['x.com', \"a.com\", \".b.org\"]\n"},
	} {
		got, err := insertAllow([]byte(tc.in), []string{"a.com", ".b.org"})
		if err != nil || string(got) != tc.want {
			t.Errorf("%s:\n got %q, %v\nwant %q", tc.name, got, err, tc.want)
		}
	}
}

func TestSaveAllows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".isolagent.toml")
	added, err := saveAllows(path, []string{"a.com", "A.com"})
	if err != nil || !slices.Equal(added, []string{"a.com"}) {
		t.Fatalf("new file: %q, %v", added, err)
	}
	added, err = saveAllows(path, []string{"a.com", ".b.org"})
	if err != nil || !slices.Equal(added, []string{".b.org"}) {
		t.Fatalf("second save: %q, %v", added, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "allow = [\"a.com\", \".b.org\"]\n" {
		t.Errorf("file: %q", got)
	}
	if added, err = saveAllows(path, []string{"a.com"}); err != nil || added != nil {
		t.Errorf("nothing new: %q, %v", added, err)
	}
}

func TestSaveAllowsRefuses(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere.toml")
	os.WriteFile(target, nil, 0o644)
	link := filepath.Join(dir, "link", ".isolagent.toml")
	os.Mkdir(filepath.Dir(link), 0o755)
	testfs.Symlink(t, target, link)
	if _, err := saveAllows(link, []string{"a.com"}); err == nil {
		t.Error("followed a symlink")
	}
	if got, _ := os.ReadFile(target); len(got) != 0 {
		t.Errorf("wrote through the symlink: %q", got)
	}
	// An allow line inside a multi-line string fools the scanner; the parse
	// check must catch that instead of writing.
	tricky := filepath.Join(dir, ".isolagent.toml")
	orig := "setup = ['''\nallow = [\"x\"]\n''']\n"
	os.WriteFile(tricky, []byte(orig), 0o644)
	if _, err := saveAllows(tricky, []string{"a.com"}); err == nil {
		t.Error("edited inside a string")
	}
	if got, _ := os.ReadFile(tricky); string(got) != orig {
		t.Errorf("file changed: %q", got)
	}
}
