package files

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPrepareMirror(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source")
	if err := Write(path, []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mode int
		want string
	}{
		{"fallback", os.O_WRONLY, ""}, // FICLONE requires a readable source.
		{"clone", os.O_RDWR, "snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := os.OpenFile(path, tc.mode, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			if tc.mode == os.O_RDWR {
				probe, err := os.CreateTemp(dir, "probe-*")
				if err != nil {
					t.Fatal(err)
				}
				defer probe.Close()
				if err := unix.IoctlFileClone(int(probe.Fd()), int(src.Fd())); err != nil {
					t.Skipf("reflinks unavailable: %v", err)
				}
			}
			dst, cloned := prepareMirror(src, filepath.Join(dir, "mirror"))
			if dst == nil {
				t.Fatal("expected a reusable private file")
			}
			defer dst.Close()
			if got := Text(dst.Name()); cloned != (tc.want != "") || got != tc.want {
				t.Fatalf("cloned=%v contents=%q, want %q", cloned, got, tc.want)
			}
		})
	}
}
