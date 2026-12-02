//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeRoot makes a directory with etc/passwd and etc/group, like an image's rootfs.
func fakeRoot(t *testing.T, passwd, group string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"passwd": passwd, "group": group} {
		if body == "" {
			continue // leave the file out
		}
		if err := os.WriteFile(filepath.Join(root, "etc", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const (
	testPasswd = "# comment\nroot:x:0:0:root:/root:/bin/bash\n\nclaude:x:1000:1000::/home/claude:/bin/zsh\nshort:x:5\n"
	testGroup  = "root:x:0:\nclaude:x:1000:\ndocker:x:999:alice,claude\nstaff:x:50:claude\nother:x:60:alice\n"
)

func TestLookupUser(t *testing.T) {
	root := fakeRoot(t, testPasswd, testGroup)
	tests := []struct {
		spec string
		want account
	}{
		{"root", account{uid: 0, gid: 0, home: "/root"}},
		{"claude", account{uid: 1000, gid: 1000, groups: []uint32{999, 50}, home: "/home/claude"}},
		{"1000", account{uid: 1000, gid: 1000, groups: []uint32{999, 50}, home: "/home/claude"}}, // uid finds the name, and so the groups
		{"claude:staff", account{uid: 1000, gid: 50, groups: []uint32{999, 50}, home: "/home/claude"}},
		{"claude:777", account{uid: 1000, gid: 777, groups: []uint32{999, 50}, home: "/home/claude"}}, // numeric gid without an entry
		{"4242", account{uid: 4242, gid: 0, home: "/"}},                                               // numeric uid without an entry, as in Docker
		{"4242:60", account{uid: 4242, gid: 60, home: "/"}},
	}
	for _, tt := range tests {
		t.Run(tt.spec, func(t *testing.T) {
			got, err := lookupUser(root, tt.spec)
			if err != nil {
				t.Fatal(err)
			}
			if got.uid != tt.want.uid || got.gid != tt.want.gid || got.home != tt.want.home || !slices.Equal(got.groups, tt.want.groups) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLookupUserRejects(t *testing.T) {
	tests := []struct {
		name, passwd, group, spec, want string
	}{
		{"unknown name", testPasswd, testGroup, "nobody-here", `user "nobody-here" not found`},
		{"unknown group", testPasswd, testGroup, "claude:nogroup", `group "nogroup" not found`},
		{"no passwd file", "", testGroup, "root", "no such file"},
		{"no group file, group named", testPasswd, "", "claude:staff", "no such file"},
		{"bad uid in entry", "bad:x:abc:0::/:/bin/sh\n", testGroup, "bad", "bad passwd entry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := lookupUser(fakeRoot(t, tt.passwd, tt.group), tt.spec)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestLookupUserWithoutGroupFile(t *testing.T) {
	a, err := lookupUser(fakeRoot(t, testPasswd, ""), "claude")
	if err != nil || a.uid != 1000 || a.gid != 1000 || len(a.groups) != 0 {
		t.Errorf("got %+v, %v; want claude with no supplementary groups", a, err)
	}
}
