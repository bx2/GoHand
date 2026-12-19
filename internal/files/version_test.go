package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVersion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file")
	if FileVersion(p).Matches(p) {
		t.Fatal("missing file matched")
	}
	if err := Write(p, []byte("old")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	v := FileVersion(p)
	if !v.Matches(p) {
		t.Fatal("unchanged file missed")
	}
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(p, []byte("now"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if v.Matches(p) {
		t.Fatal("in-place edit missed")
	}
	v = FileVersion(p)
	if err := Write(p, []byte("new")); err != nil || v.Matches(p) {
		t.Fatal(err, "atomic replacement missed")
	}
}
