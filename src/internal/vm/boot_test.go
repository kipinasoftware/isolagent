package vm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelCmdline(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"initrd", Config{Initrd: "initrd.cpio"}, "console=" + consoleDev + " quiet"},
		{"initrd with a disk attached (the builder)", Config{Initrd: "initrd.cpio", Disk: "build.ext4"}, "console=" + consoleDev + " quiet"},
		{"disk only: boot from it", Config{Disk: "image.ext4"}, "console=" + consoleDev + " quiet root=" + rootDev + " rw init=/sbin/agentd"},
		{"explicit command line wins", Config{Initrd: "i", Cmdline: "console=hvc0 rdinit=/x"}, "console=hvc0 rdinit=/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := kernelCmdline(tt.cfg); err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if _, err := kernelCmdline(Config{}); err == nil || !strings.Contains(err.Error(), "nothing to boot") {
		t.Errorf("no initrd and no disk: got %v", err)
	}
}

func TestCheckShares(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "f")
	os.WriteFile(file, nil, 0o644)
	missing := filepath.Join(dir, "nope")
	// The OS's own words for a missing file: "no such file or directory" on
	// Unix, "The system cannot find the file specified." on Windows.
	_, statErr := os.Stat(missing)
	notExist := errors.Unwrap(statErr).Error()
	ok := []Share{{Tag: "work", Path: dir}, {Tag: "state", Path: dir, ReadOnly: true}}
	if err := checkShares(ok); err != nil {
		t.Errorf("valid shares rejected: %v", err)
	}
	if err := checkShares(nil); err != nil {
		t.Errorf("no shares rejected: %v", err)
	}
	tests := []struct {
		name   string
		shares []Share
		want   string
	}{
		{"empty tag", []Share{{Path: dir}}, "must be 1 to 36 bytes"},
		{"tag too long", []Share{{Tag: strings.Repeat("t", 37), Path: dir}}, "must be 1 to 36 bytes"},
		{"duplicate tag", []Share{{Tag: "work", Path: dir}, {Tag: "work", Path: dir}}, "used twice"},
		{"relative path", []Share{{Tag: "work", Path: "rel/dir"}}, "must be absolute"},
		{"missing folder", []Share{{Tag: "work", Path: missing}}, notExist},
		{"a file", []Share{{Tag: "work", Path: file}}, "not a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkShares(tt.shares); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}
