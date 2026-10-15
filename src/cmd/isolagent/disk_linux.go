package main

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// reflink makes dst share src's data blocks (FICLONE). A var so tests can
// pretend the filesystem can't.
var reflink = func(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}

// cloneFile makes dst a copy of src: a reflink where the filesystem has them
// (btrfs, xfs), else a sparse copy, which only takes space for the data the
// image holds. dst must not exist.
func cloneFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	err = reflink(out, in)
	if !noReflink(err) {
		return err
	}
	return sparseCopy(out, in, fi.Size())
}

// noReflink reports whether err means "this filesystem can't clone here":
// not supported, across filesystems, or not a regular file on one.
func noReflink(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTTY)
}

// sparseCopy copies the data ranges of src (size bytes) into the empty file
// dst and leaves the holes as holes, so an 8 GiB image holding 1 GiB uses
// 1 GiB. A filesystem without hole reporting just reads the whole file as data.
func sparseCopy(dst, src *os.File, size int64) error {
	var off int64
	for off < size {
		data, err := src.Seek(off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) { // no data after off: the rest is a hole
			break
		}
		if err != nil {
			return err
		}
		hole, err := src.Seek(data, unix.SEEK_HOLE)
		if err != nil {
			return err
		}
		if _, err := src.Seek(data, io.SeekStart); err != nil {
			return err
		}
		if _, err := dst.Seek(data, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(dst, src, hole-data); err != nil {
			return err
		}
		off = hole
	}
	return dst.Truncate(size)
}
