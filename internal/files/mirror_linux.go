package files

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// On filesystems without reflinks, reuse the private destination for the
// ordinary write. Discard any partial data left by a failed clone first.
func prepareMirror(src *os.File, path string) (*os.File, bool) {
	dst, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return nil, false
	}
	if unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) == nil {
		return dst, true
	}
	if err := dst.Truncate(0); err != nil {
		dst.Close()
		os.Remove(dst.Name())
		return nil, false
	}
	return dst, false
}
