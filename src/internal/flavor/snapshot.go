package flavor

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Snapshot copies the flavor directory src to dst, replacing what was there,
// and returns a digest of the copy and the files in it. A project's flavor
// is used from such a copy, outside the VM's reach, so the agent can't change
// what was approved: not before the build, and not the allow rules the gate
// re-reads while the sandbox runs. Only directories and regular files are
// copied; a symlink is an error, since it could pull a file from outside the
// repository into the image.
func Snapshot(src, dst string) (digest string, files []string, err error) {
	if err := os.RemoveAll(dst); err != nil {
		return "", nil, err
	}
	// Read through os.Root, and check the opened file, not the name: the
	// agent can write the folder, and could swap a file for a symlink after
	// the walk saw it. A root can't be left through a symlink.
	root, err := os.OpenRoot(src)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	h := sha256.New()
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case !d.Type().IsRegular():
			return fmt.Errorf("%s: only regular files and folders, not a symlink or device", rel)
		}
		in, err := root.Open(rel)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s: only regular files and folders, not a symlink or device", rel)
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%o\x00", rel, info.Mode().Perm())
		if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
			out.Close()
			return err
		}
		h.Write([]byte{0})
		files = append(files, rel)
		return out.Close()
	})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), files, nil
}
