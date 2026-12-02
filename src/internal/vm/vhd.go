package vm

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// A fixed-size VHD is a raw disk image with a 512-byte footer after the
// data. Hyper-V attaches VHDs but not raw files, so the Windows backend turns
// a raw image into one by appending the footer: no copy, and the guest sees
// the same bytes. Other backends attach the file as raw, where the footer is
// 512 bytes past the end of the filesystem, which nothing reads.
const vhdFooterSize = 512

var vhdCookie = []byte("conectix")

// vhdFooter is the footer of a fixed VHD of size bytes, per the Virtual Hard
// Disk Image Format Specification (all fields big-endian).
func vhdFooter(size int64, now time.Time) ([]byte, error) {
	if size <= 0 || size%512 != 0 {
		return nil, fmt.Errorf("disk size %d is not a positive multiple of 512", size)
	}
	f := make([]byte, vhdFooterSize)
	be := binary.BigEndian
	copy(f[0:], vhdCookie)
	be.PutUint32(f[8:], 2)                                      // features: reserved bit, always set
	be.PutUint32(f[12:], 0x00010000)                            // format version 1.0
	be.PutUint64(f[16:], 0xFFFFFFFFFFFFFFFF)                    // data offset: none, for a fixed disk
	be.PutUint32(f[24:], uint32(now.Sub(vhdEpoch)/time.Second)) // #nosec G115 -- seconds since 2000 fit until 2136
	copy(f[28:], "isoa")                                        // creator application
	be.PutUint32(f[32:], 0x00010000)                            // creator version
	copy(f[36:], "Wi2k")                                        // creator host OS
	be.PutUint64(f[40:], uint64(size))                          // original size
	be.PutUint64(f[48:], uint64(size))                          // current size
	be.PutUint32(f[56:], vhdGeometry(size))                     // cylinders, heads, sectors per track
	be.PutUint32(f[60:], 2)                                     // disk type: fixed
	if _, err := rand.Read(f[68:84]); err != nil {              // unique id
		return nil, err
	}
	be.PutUint32(f[64:], vhdChecksum(f))
	return f, nil
}

var vhdEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// vhdChecksum is the ones' complement of the sum of the footer's bytes,
// with the checksum field (bytes 64-67) counted as zero.
func vhdChecksum(f []byte) uint32 {
	var sum uint32
	for i, b := range f {
		if i < 64 || i >= 68 {
			sum += uint32(b)
		}
	}
	return ^sum
}

// vhdGeometry is the CHS geometry the specification derives from the size
// (appendix "CHS Calculation"), packed as cylinders(16) heads(8) sectors(8).
func vhdGeometry(size int64) uint32 {
	total := size / 512
	if total > 65535*16*255 {
		total = 65535 * 16 * 255
	}
	var spt, heads, cth int64
	if total >= 65535*16*63 {
		spt, heads = 255, 16
		cth = total / spt
	} else {
		spt = 17
		cth = total / spt
		heads = (cth + 1023) / 1024
		if heads < 4 {
			heads = 4
		}
		if cth >= heads*1024 || heads > 16 {
			spt, heads = 31, 16
			cth = total / spt
		}
		if cth >= heads*1024 {
			spt, heads = 63, 16
			cth = total / spt
		}
	}
	cyl := cth / heads
	return uint32(cyl)<<16 | uint32(heads)<<8 | uint32(spt) // #nosec G115 -- capped above: cyl <= 65535, heads <= 16, spt <= 255
}

// isVHD reports whether the file ends in a VHD footer, and its data size.
func isVHD(f *os.File) (bool, int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return false, 0, err
	}
	if fi.Size() < vhdFooterSize {
		return false, fi.Size(), nil
	}
	footer := make([]byte, vhdFooterSize)
	if _, err := f.ReadAt(footer, fi.Size()-vhdFooterSize); err != nil {
		return false, 0, err
	}
	if !bytes.Equal(footer[:8], vhdCookie) {
		return false, fi.Size(), nil
	}
	if binary.BigEndian.Uint32(footer[64:]) != vhdChecksum(footer) {
		return false, 0, errors.New("VHD footer with a bad checksum")
	}
	return true, fi.Size() - vhdFooterSize, nil
}

// vhdxSignature starts every VHDX file (its file type identifier).
var vhdxSignature = []byte("vhdxfile")

// isVHDX reports whether the file is a VHDX (dynamic or differencing).
func isVHDX(f *os.File) (bool, error) {
	sig := make([]byte, len(vhdxSignature))
	if _, err := f.ReadAt(sig, 0); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return bytes.Equal(sig, vhdxSignature), nil
}

// makeVHD appends a fixed-VHD footer to the raw disk image at path, unless it
// already has one or is a VHDX.
func makeVHD(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if x, err := isVHDX(f); err != nil || x {
		return err
	}
	ok, size, err := isVHD(f)
	if err != nil || ok {
		return err
	}
	footer, err := vhdFooter(size, time.Now())
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	if _, err := f.Write(footer); err != nil {
		return err
	}
	return f.Close()
}
