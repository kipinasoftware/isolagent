package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// diffContext is how many unchanged lines show around a change.
const diffContext = 2

// maxDiffCells caps the LCS table: files in a flavor are small (settings, a
// Dockerfile), and a bigger pair is only reported as changed.
const maxDiffCells = 4_000_000

// diffLines is a line diff of a and b: lines only in a start with "-", lines
// only in b with "+", and up to diffContext unchanged lines (" ") around each
// change, with "…" where unchanged lines are left out. Nil when they're equal.
func diffLines(a, b string) []string {
	x, y := strings.Split(strings.TrimSuffix(a, "\n"), "\n"), strings.Split(strings.TrimSuffix(b, "\n"), "\n")
	if a == b {
		return nil
	}
	if a == "" {
		x = nil
	}
	if b == "" {
		y = nil
	}
	if (len(x)+1)*(len(y)+1) > maxDiffCells {
		return []string{"… (too long to show: changed)"}
	}
	// lcs[i][j] is the longest common subsequence of x[i:] and y[j:].
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var ops []string
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			ops = append(ops, " "+x[i])
			i, j = i+1, j+1
		case i < len(x) && (j == len(y) || lcs[i+1][j] >= lcs[i][j+1]): // removals first, as in diff -u
			ops = append(ops, "-"+x[i])
			i++
		default:
			ops = append(ops, "+"+y[j])
			j++
		}
	}
	// Keep the changes and their context.
	keep := make([]bool, len(ops))
	for k, op := range ops {
		if op[0] != ' ' {
			for c := max(0, k-diffContext); c <= min(len(ops)-1, k+diffContext); c++ {
				keep[c] = true
			}
		}
	}
	var out []string
	for k, op := range ops {
		switch {
		case keep[k]:
			out = append(out, op)
		case k == 0 || keep[k-1]:
			out = append(out, "…")
		}
	}
	return out
}

// dirDiff describes how the files under newDir differ from those under
// oldDir: per file a header line ("Dockerfile:", "new: x", "removed: x")
// followed by diffLines output. Both are flavor snapshots: regular files only.
func dirDiff(oldDir, newDir string) ([]string, error) {
	oldFiles, err := snapshotFiles(oldDir)
	if err != nil {
		return nil, err
	}
	newFiles, err := snapshotFiles(newDir)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for n := range oldFiles {
			if !yield(n) {
				return
			}
		}
		for n := range newFiles {
			if _, dup := oldFiles[n]; !dup && !yield(n) {
				return
			}
		}
	})
	var out []string
	for _, n := range names {
		o, inOld := oldFiles[n]
		f, inNew := newFiles[n]
		switch {
		case !inNew:
			out = append(out, "removed: "+n)
		case !inOld:
			out = append(out, "new: "+n)
			out = append(out, textDiff("", string(f.data))...)
		case o.mode != f.mode && bytes.Equal(o.data, f.data):
			out = append(out, fmt.Sprintf("%s: mode %o → %o", n, o.mode, f.mode))
		case !bytes.Equal(o.data, f.data):
			if o.mode != f.mode {
				out = append(out, fmt.Sprintf("%s: (mode %o → %o)", n, o.mode, f.mode))
			} else {
				out = append(out, n+":")
			}
			out = append(out, textDiff(string(o.data), string(f.data))...)
		}
	}
	return out, nil
}

// textDiff is diffLines, or a note for binary content.
func textDiff(a, b string) []string {
	if strings.ContainsRune(a, 0) || strings.ContainsRune(b, 0) {
		return []string{"… (binary: changed)"}
	}
	return diffLines(a, b)
}

type snapFile struct {
	data []byte
	mode fs.FileMode
}

// snapshotFiles reads the regular files under dir by relative path.
func snapshotFiles(dir string) (map[string]snapFile, error) {
	files := map[string]snapFile{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p) // #nosec G304 -- a flavor snapshot isolagent wrote in the instance dir
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		files[rel] = snapFile{data, info.Mode().Perm()}
		return nil
	})
	return files, err
}
