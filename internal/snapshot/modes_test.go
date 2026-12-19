package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestorePrivateModes(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	s := New(dir)
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(name string, want os.FileMode) {
		t.Helper()
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%q: mode %#o, want %#o", name, got, want)
		}
	}
	snap := func() string {
		t.Helper()
		id, err := s.Capture()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const gone = "deleted\nname"
	write("private", "before", 0600)
	write("script", "before", 0750)
	write(gone, "gone", 0640)
	write("later", "before", 0644)
	before := snap()
	write("private", "after", 0600)
	write("script", "after", 0644)
	write("new", "new", 0600)
	write("later", "after", 0644)
	if err := os.Remove(filepath.Join(dir, gone)); err != nil {
		t.Fatal(err)
	}
	after := snap()
	if err := os.Chmod(filepath.Join(dir, "later"), 0600); err != nil {
		t.Fatal(err)
	}
	pairs := []Pair{{Before: before, After: after}}
	check := func() { mode("private", 0600); mode("script", 0750); mode(gone, 0640); mode("later", 0600) }
	failed := errors.New("record failed")
	if _, err := s.Apply(pairs, nil, func() error { check(); return failed }); err != failed {
		t.Fatalf("unexpected rollback: %v", err)
	}
	mode("private", 0600)
	mode("script", 0644)
	mode("new", 0600)
	mode("later", 0600)
	if _, err := s.Restore(pairs, false); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestLegacyRestoreStaysPrivate(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	s := New(dir)
	path := filepath.Join(dir, "private")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := func() string {
		t.Helper()
		id, err := s.Capture()
		if err != nil {
			t.Fatal(err)
		}
		return id[:strings.LastIndexByte(id, ':')]
	}
	before := legacy()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	after := legacy()
	if _, err := s.Restore([]Pair{{Before: before, After: after}}, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
}
