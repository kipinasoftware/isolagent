package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// sparseImage makes a 16 MiB file that holds data only at the start, at 4 MiB
// and at the very end.
func sparseImage(t *testing.T) (path string, want []byte) {
	t.Helper()
	const size = 16 << 20
	path = filepath.Join(t.TempDir(), "image.ext4")
	want = make([]byte, size)
	copy(want, "start")
	copy(want[4<<20:], bytes.Repeat([]byte("mid"), 100000)) // spans several blocks
	copy(want[size-3:], "end")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for _, o := range []int64{0, 4 << 20, size - 3} {
		end := o + 300000
		if o == 0 {
			end = 5
		}
		if o == size-3 {
			end = size
		}
		if _, err := f.WriteAt(want[o:end], o); err != nil {
			t.Fatal(err)
		}
	}
	return path, want
}

func allocated(t *testing.T, path string) int64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st.Blocks * 512
}

func TestCloneFileFallsBackToSparseCopy(t *testing.T) {
	old := reflink
	defer func() { reflink = old }()
	for _, errno := range []error{unix.EOPNOTSUPP, unix.EXDEV, unix.EINVAL, unix.ENOTTY} {
		t.Run(errno.Error(), func(t *testing.T) {
			reflink = func(dst, src *os.File) error { return errno }
			image, want := sparseImage(t)
			clone := image + ".clone"
			if err := cloneFile(image, clone); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(clone)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("clone differs from the image (read err %v)", err)
			}
			if a := allocated(t, clone); a > 4<<20 {
				t.Errorf("clone allocates %d bytes of a mostly-empty 16 MiB image: holes were filled", a)
			}
			fi, _ := os.Stat(clone)
			if fi.Size() != int64(len(want)) {
				t.Errorf("size %d, want %d", fi.Size(), len(want))
			}
		})
	}
}

func TestCloneFileOtherReflinkErrorsAreReported(t *testing.T) {
	old := reflink
	defer func() { reflink = old }()
	reflink = func(dst, src *os.File) error { return unix.EIO }
	image, _ := sparseImage(t)
	clone := image + ".clone"
	if err := cloneFile(image, clone); !errors.Is(err, unix.EIO) {
		t.Fatalf("err = %v, want EIO", err)
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Errorf("a partial clone was left behind: %v", err)
	}
}

func TestCloneFileRefusesToOverwrite(t *testing.T) {
	image, _ := sparseImage(t)
	clone := image + ".clone"
	if err := os.WriteFile(clone, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cloneFile(image, clone); err == nil {
		t.Fatal("overwrote an existing file")
	}
	if b, _ := os.ReadFile(clone); string(b) != "keep me" {
		t.Errorf("existing file now holds %q", b)
	}
}

func TestSparseCopyOfAFileWithoutHoles(t *testing.T) {
	src := filepath.Join(t.TempDir(), "full")
	content := bytes.Repeat([]byte("x"), 100000)
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cloneFile(src, src+".c"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(src + ".c"); !bytes.Equal(got, content) {
		t.Error("copy differs")
	}
}

// The real reflink path: works where the temp dir is on btrfs or xfs, else
// this takes the fallback; either way the clone must be an independent copy.
func TestCloneFileOnThisFilesystem(t *testing.T) {
	image, want := sparseImage(t)
	clone := image + ".clone"
	if err := cloneFile(image, clone); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(clone); !bytes.Equal(got, want) {
		t.Fatal("clone differs")
	}
	if err := os.WriteFile(clone, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(image); !bytes.Equal(got, want) {
		t.Error("writing the clone changed the image")
	}
}
