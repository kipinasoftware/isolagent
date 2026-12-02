//go:build !windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// account is who a session runs as, looked up in the image's own user database.
type account struct {
	uid, gid uint32
	groups   []uint32 // supplementary groups: the user's memberships in /etc/group
	home     string
}

// lookupUser resolves a Docker USER value ("name", "uid", "name:group" or
// "uid:gid") against root's /etc/passwd and /etc/group, the way Docker does
// inside the image: a numeric uid with no passwd entry is allowed and gets
// gid 0 and home /.
func lookupUser(root, spec string) (account, error) {
	userPart, groupPart, hasGroup := strings.Cut(spec, ":")
	passwd, err := readDB(filepath.Join(root, "etc/passwd"))
	if err != nil {
		return account{}, err
	}

	var a account
	name := ""
	if f := findEntry(passwd, userPart, 7); f != nil {
		uid, err1 := strconv.ParseUint(f[2], 10, 32)
		gid, err2 := strconv.ParseUint(f[3], 10, 32)
		if err := errors.Join(err1, err2); err != nil {
			return account{}, fmt.Errorf("bad passwd entry for %s: %w", f[0], err)
		}
		name = f[0]
		a = account{uid: uint32(uid), gid: uint32(gid), home: f[5]}
	} else if uid, err := strconv.ParseUint(userPart, 10, 32); err == nil {
		a = account{uid: uint32(uid), home: "/"}
	} else {
		return account{}, fmt.Errorf("user %q not found in %s", userPart, filepath.Join(root, "etc/passwd"))
	}

	groups, err := readDB(filepath.Join(root, "etc/group"))
	if err != nil && !(errors.Is(err, fs.ErrNotExist) && !hasGroup) {
		return account{}, err // /etc/group may be missing, unless a group was named
	}
	if hasGroup {
		if f := findEntry(groups, groupPart, 3); f != nil {
			gid, err := strconv.ParseUint(f[2], 10, 32)
			if err != nil {
				return account{}, fmt.Errorf("bad group entry for %s: %w", f[0], err)
			}
			a.gid = uint32(gid)
		} else if gid, err := strconv.ParseUint(groupPart, 10, 32); err == nil {
			a.gid = uint32(gid)
		} else {
			return account{}, fmt.Errorf("group %q not found in %s", groupPart, filepath.Join(root, "etc/group"))
		}
	}
	for _, f := range groups {
		if name != "" && len(f) >= 4 && slices.Contains(strings.Split(f[3], ","), name) {
			if gid, err := strconv.ParseUint(f[2], 10, 32); err == nil {
				a.groups = append(a.groups, uint32(gid))
			}
		}
	}
	return a, nil
}

// findEntry returns the entry whose name (field 0) is key, or else whose id
// (field 2) is key. Entries with fewer than minFields fields are skipped.
func findEntry(entries [][]string, key string, minFields int) []string {
	for _, byName := range []bool{true, false} {
		for _, f := range entries {
			if len(f) >= minFields && ((byName && f[0] == key) || (!byName && f[2] == key)) {
				return f
			}
		}
	}
	return nil
}

// readDB reads a colon-separated file like /etc/passwd, skipping blank lines
// and comments.
func readDB(path string) ([][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries [][]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			entries = append(entries, strings.Split(line, ":"))
		}
	}
	return entries, sc.Err()
}
