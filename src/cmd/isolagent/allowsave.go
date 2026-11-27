package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/kipinasoftware/isolagent/internal/config"
)

// saveAllows adds rules to the allow list of the project settings file at
// path, creating it if needed, and returns the rules it added (those the file
// didn't have). The edit is textual, so comments and layout stay, and it is
// checked by parsing: the result must be the old settings plus exactly these
// rules, or nothing is written.
//
// The agent can write the project directory, so the file isn't trusted: a
// symlink or anything but a regular file is refused, and the new content
// goes to a temp file renamed over the path, which replaces a symlink planted
// meanwhile instead of following it. The approval isn't touched: the next
// start shows the change and asks, like any other edit.
func saveAllows(path string, rules []string) ([]string, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	before, err := config.ParseSettings(path, old)
	if err != nil {
		return nil, err
	}
	var have []string
	if before != nil {
		have = before.Allow
	}
	var add []string
	for _, r := range rules {
		if !slices.ContainsFunc(append(have, add...), func(h string) bool { return strings.EqualFold(h, r) }) {
			add = append(add, r)
		}
	}
	if len(add) == 0 {
		return nil, nil
	}
	content, err := insertAllow(old, add)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	after, err := config.ParseSettings(path, content)
	if err != nil {
		return nil, fmt.Errorf("editing %s would break it: %w", path, err)
	}
	want := config.Settings{}
	if before != nil {
		want = *before
	}
	want.Allow = append(slices.Clone(have), add...)
	want.Raw, after.Raw = nil, nil
	if !reflect.DeepEqual(&want, after) {
		return nil, fmt.Errorf("%s: couldn't add to its allow list safely; add %s by hand", path, strings.Join(add, ", "))
	}
	return add, writeReplace(path, content)
}

// readRegular reads path without following a symlink or blocking on a FIFO.
// No file is empty content.
func readRegular(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- the project file, checked below
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w (a symlink isn't followed)", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a regular file", path)
	}
	return io.ReadAll(f)
}

// writeReplace writes content to a new temp file next to path and renames it
// over path.
func writeReplace(path string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".isolagent.toml.*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone after the rename anyway
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var allowKey = regexp.MustCompile(`(?m)^[ \t]*allow[ \t]*=[ \t]*\[`)

// insertAllow adds rules to the allow array in src, or appends an allow line
// when there is none. A multi-line array gets one rule per line before its
// closing bracket, indented like its first entry; a one-line array gets them
// before its bracket. saveAllows checks the result.
func insertAllow(src []byte, rules []string) ([]byte, error) {
	quoted := make([]string, len(rules))
	for i, r := range rules {
		quoted[i] = fmt.Sprintf("%q", r)
	}
	loc := allowKey.FindIndex(src)
	if loc == nil {
		out := slices.Clone(src)
		if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		return append(out, "allow = ["+strings.Join(quoted, ", ")+"]\n"...), nil
	}
	open := loc[1] - 1
	end, last, err := arrayEnd(src, open)
	if err != nil {
		return nil, err
	}
	comma := src[last] != '[' && src[last] != ','
	lineStart := bytes.LastIndexByte(src[:end], '\n') + 1
	if bytes.Contains(src[open:end], []byte("\n")) && len(bytes.TrimSpace(src[lineStart:end])) == 0 {
		indent := "  "
		if first := firstEntryIndent(src[open+1 : end]); first != "" {
			indent = first
		}
		var b strings.Builder
		for _, q := range quoted {
			b.WriteString(indent + q + ",\n")
		}
		return splice(src, last, comma, lineStart, b.String()), nil
	}
	text := strings.Join(quoted, ", ")
	if src[last] == ',' {
		text = " " + text
	}
	return splice(src, last, comma, last+1, text), nil
}

// splice inserts text at pos, and a comma right after src[last] when comma.
func splice(src []byte, last int, comma bool, pos int, text string) []byte {
	var out []byte
	out = append(out, src[:last+1]...)
	if comma {
		out = append(out, ',')
		if pos == last+1 {
			out = append(out, ' ')
		}
	}
	out = append(out, src[last+1:pos]...)
	out = append(out, text...)
	return append(out, src[pos:]...)
}

// arrayEnd finds the bracket closing the array that opens at src[open], and
// the last character before it that isn't space or a comment (the opening
// bracket, a comma or the end of an entry). Strings and comments are skipped.
func arrayEnd(src []byte, open int) (end, last int, err error) {
	depth := 0
	last = open
	for i := open; i < len(src); i++ {
		switch c := src[i]; {
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case c == '"' || c == '\'':
			j, ok := stringEnd(src, i)
			if !ok {
				return 0, 0, errors.New("unterminated string in the allow list")
			}
			i, last = j, j
			continue
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return i, last, nil
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			continue
		}
		last = i
	}
	return 0, 0, errors.New("the allow list has no closing bracket")
}

// stringEnd is the index of the quote closing the string that starts at
// src[i]. Multi-line strings aren't expected in an allow list; the parse
// check in saveAllows catches anything this misreads.
func stringEnd(src []byte, i int) (int, bool) {
	q := src[i]
	for j := i + 1; j < len(src) && src[j] != '\n'; j++ {
		switch {
		case q == '"' && src[j] == '\\':
			j++
		case src[j] == q:
			return j, true
		}
	}
	return 0, false
}

// firstEntryIndent is the indentation of the first line in body (an array's
// inside) that starts with a quote.
func firstEntryIndent(body []byte) string {
	for _, l := range strings.Split(string(body), "\n") {
		if t := strings.TrimLeft(l, " \t"); strings.HasPrefix(t, `"`) || strings.HasPrefix(t, "'") {
			return l[:len(l)-len(t)]
		}
	}
	return ""
}
