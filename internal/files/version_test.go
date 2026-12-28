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

func TestWriteVersionMirror(t *testing.T) {
	dir := t.TempDir()
	path, mirror := filepath.Join(dir, "editable"), filepath.Join(dir, "mirror")
	v, err := WriteVersion(path, mirror, []byte("accepted"))
	if err != nil || !v.Matches(path) || Text(path) != "accepted" || Text(mirror) != "accepted" {
		t.Fatal("bad file pair or version", err)
	}
	a, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(mirror)
	if err != nil || os.SameFile(a, b) || a.Mode().Perm() != 0600 || b.Mode().Perm() != 0600 {
		t.Fatal("expected independent private files", err)
	}
	if err := os.WriteFile(mirror, []byte("changed"), 0600); err != nil || Text(path) != "accepted" {
		t.Fatal("mirror edit changed primary", err)
	}
}

func TestMirrorIgnoresEditDuringPublication(t *testing.T) {
	dir := t.TempDir()
	path, mirror := filepath.Join(dir, "editable"), filepath.Join(dir, "mirror")
	if err := Write(mirror, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	err := write(path, mirror, []byte("next"), func(tmp, dst string) error {
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
		if Text(mirror) != "previous" {
			t.Error("mirror was replaced before primary publication")
		}
		return os.WriteFile(dst, []byte("edited"), 0600)
	})
	if err != nil || Text(path) != "edited" || Text(mirror) != "next" {
		t.Fatal("external edit leaked into recovery", err)
	}
}

func TestWriteVersionMirrorFailures(t *testing.T) {
	dir := t.TempDir()
	path, mirror := filepath.Join(dir, "editable"), filepath.Join(dir, "mirror")
	blocked := filepath.Join(dir, "directory")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Write(mirror, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteVersion(blocked, mirror, []byte("next")); err == nil || Text(mirror) != "previous" {
		t.Fatal("published mirror despite primary failure")
	}
	for _, dest := range []string{blocked, filepath.Join(dir, "missing", "mirror")} {
		v, err := WriteVersion(path, dest, []byte(dest))
		if err == nil || !v.Matches(path) || Text(path) != dest {
			t.Fatal("mirror failure lost published primary or version", err)
		}
	}
	if temps, err := filepath.Glob(filepath.Join(dir, ".tmp-*")); err != nil || len(temps) != 0 {
		t.Fatal("leaked temporary files", temps, err)
	}
}
