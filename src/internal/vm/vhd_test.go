package vm

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVHDGeometry(t *testing.T) {
	tests := []struct {
		size                int64
		cyl, heads, sectors uint32
	}{
		{256 << 20, 520, 16, 63},                  // the spec's algorithm settles on 63 sectors per track
		{64 << 20, 963, 8, 17},                    // small: 17 sectors per track
		{1 << 40, 65535, 16, 255},                 // past the CHS limit: capped
		{8 << 30, 16644, 16, 63},                  // a typical image
		{2 << 20, 60, 4, 17},                      // tiny: at least 4 heads
		{(65535 * 16 * 63) * 512, 16191, 16, 255}, // at the 63-sector limit: 255 per track
	}
	for _, tt := range tests {
		g := vhdGeometry(tt.size)
		got := [3]uint32{g >> 16, g >> 8 & 0xff, g & 0xff}
		if want := [3]uint32{tt.cyl, tt.heads, tt.sectors}; got != want {
			t.Errorf("size %d: got C/H/S %v, want %v", tt.size, got, want)
		}
	}
}

func TestVHDFooter(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	f, err := vhdFooter(256<<20, now)
	if err != nil {
		t.Fatal(err)
	}
	be := binary.BigEndian
	switch {
	case len(f) != vhdFooterSize:
		t.Errorf("footer is %d bytes", len(f))
	case !bytes.Equal(f[:8], vhdCookie):
		t.Errorf("cookie %q", f[:8])
	case be.Uint64(f[48:]) != 256<<20:
		t.Errorf("current size %d", be.Uint64(f[48:]))
	case be.Uint32(f[60:]) != 2:
		t.Errorf("disk type %d, want 2 (fixed)", be.Uint32(f[60:]))
	case be.Uint32(f[64:]) != vhdChecksum(f):
		t.Errorf("checksum %x, want %x", be.Uint32(f[64:]), vhdChecksum(f))
	case be.Uint32(f[24:]) != uint32(now.Sub(vhdEpoch)/time.Second):
		t.Errorf("timestamp %d", be.Uint32(f[24:]))
	}
	for _, size := range []int64{0, -512, 1000} {
		if _, err := vhdFooter(size, now); err == nil {
			t.Errorf("size %d: no error", size)
		}
	}
}

func TestMakeVHD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.ext4")
	data := bytes.Repeat([]byte{0xab}, 4096)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second call finds the footer and leaves the file alone
		if err := makeVHD(path); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != len(data)+vhdFooterSize || !bytes.Equal(b[:len(data)], data) {
			t.Fatalf("file is %d bytes, want the data and one footer (%d)", len(b), len(data)+vhdFooterSize)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if ok, size, err := isVHD(f); !ok || size != int64(len(data)) || err != nil {
		t.Errorf("isVHD: %v, %d, %v; want true, %d", ok, size, err, len(data))
	}

	// A corrupt footer is an error, not a raw disk to append another one to.
	b, _ := os.ReadFile(path)
	b[len(b)-1] ^= 0xff
	b[len(b)-vhdFooterSize+64] ^= 0xff
	os.WriteFile(path, b, 0o644)
	if err := makeVHD(path); err == nil {
		t.Error("bad checksum: no error")
	}

	odd := filepath.Join(t.TempDir(), "odd")
	os.WriteFile(odd, make([]byte, 1000), 0o644)
	if err := makeVHD(odd); err == nil {
		t.Error("size not a multiple of 512: no error")
	}
}
