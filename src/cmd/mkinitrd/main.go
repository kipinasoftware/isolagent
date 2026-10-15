// mkinitrd turns rootfs tarballs (the Alpine minirootfs, plus Alpine .apk
// packages, which are gzipped tar too) and the agentd binary into a newc cpio
// initramfs with agentd as /init. Later tarballs add to earlier ones.
//
//	mkinitrd -rootfs alpine.tar.gz [-rootfs pkg.apk ...] -init bin/agentd -o .out/initrd.cpio [-gzip] [-add src:dst ...]
package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
)

const (
	sIFDIR = 0o040000
	sIFREG = 0o100000
	sIFLNK = 0o120000
	sIFCHR = 0o020000
)

func main() {
	var rootfs []string
	flag.Func("rootfs", "rootfs .tar, .tar.gz or .apk; repeatable", func(v string) error {
		rootfs = append(rootfs, v)
		return nil
	})
	initBin := flag.String("init", "", "binary to install as /init")
	out := flag.String("o", "initrd.cpio", "output file")
	gz := flag.Bool("gzip", false, "gzip-compress the archive")
	var extra [][2]string
	flag.Func("add", "extra executable as `src:dst` (dst relative to /); repeatable", func(v string) error {
		src, dst, ok := strings.Cut(v, ":")
		if !ok || src == "" || dst == "" {
			return fmt.Errorf("want src:dst, got %q", v)
		}
		extra = append(extra, [2]string{src, strings.TrimPrefix(path.Clean("/"+dst), "/")})
		return nil
	})
	flag.Parse()
	if len(rootfs) == 0 || *initBin == "" {
		flag.Usage()
		os.Exit(2)
	}

	f, err := os.Create(*out)
	check(err)
	defer f.Close()
	bw := bufio.NewWriterSize(f, 1<<20)
	var w io.Writer = bw
	var zw *gzip.Writer
	if *gz {
		zw = gzip.NewWriter(bw)
		w = zw
	}
	cw := &cpioWriter{w: w, ino: 1}

	for _, r := range rootfs {
		check(copyTar(cw, r))
	}

	initData, err := os.ReadFile(*initBin)
	check(err)
	cw.write("init", sIFREG|0o755, 0, 0, initData)
	for _, e := range extra {
		data, err := os.ReadFile(e[0])
		check(err)
		cw.write(e[1], sIFREG|0o755, 0, 0, data)
	}
	cw.write("dev/console", sIFCHR|0o600, 5, 1, nil)
	cw.write("TRAILER!!!", 0, 0, 0, nil)
	check(cw.err)

	if zw != nil {
		check(zw.Close())
	}
	check(bw.Flush())
}

func copyTar(cw *cpioWriter, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReader(f)
	var r io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		// gzip; an .apk is several gzip streams in a row, which gzip.Reader reads as one
		if r, err = gzip.NewReader(br); err != nil {
			return err
		}
	}

	files := map[string][]byte{} // for resolving hardlinks
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		// .PKGINFO, .SIGN.* and install scripts are apk metadata, not files
		if p == "" || p == "init" || (strings.HasPrefix(p, ".") && !strings.Contains(p, "/")) {
			continue
		}
		perm := int64(h.Mode) & 0o7777
		switch h.Typeflag {
		case tar.TypeDir:
			cw.write(p, sIFDIR|perm, 0, 0, nil)
		case tar.TypeReg:
			data, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			files[p] = data
			cw.write(p, sIFREG|perm, 0, 0, data)
		case tar.TypeSymlink:
			cw.write(p, sIFLNK|0o777, 0, 0, []byte(h.Linkname))
		case tar.TypeLink:
			target := strings.TrimPrefix(path.Clean("/"+h.Linkname), "/")
			cw.write(p, sIFREG|perm, 0, 0, files[target])
		default:
			log.Printf("skipping %s (type %c)", p, h.Typeflag)
		}
	}
}

type cpioWriter struct {
	w   io.Writer
	ino int
	n   int64
	err error
}

// write emits one newc entry. Everything is owned by root.
func (c *cpioWriter) write(name string, mode int64, rdevMajor, rdevMinor int, data []byte) {
	if c.err != nil {
		return
	}
	hdr := fmt.Sprintf("070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X",
		c.ino, mode, 0, 0, 1, 0, len(data), 0, 0, rdevMajor, rdevMinor, len(name)+1, 0)
	c.ino++
	c.put([]byte(hdr))
	c.put(append([]byte(name), 0))
	c.pad()
	c.put(data)
	c.pad()
}

func (c *cpioWriter) put(b []byte) {
	if c.err != nil {
		return
	}
	n, err := c.w.Write(b)
	c.n += int64(n)
	c.err = err
}

func (c *cpioWriter) pad() {
	if r := c.n % 4; r != 0 {
		c.put(make([]byte, 4-r))
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
