package snapshot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestore(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	s := New(dir)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string { b, _ := os.ReadFile(filepath.Join(dir, path)); return string(b) }
	snap := func() string {
		t.Helper()
		v, err := s.Capture()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	write("example", "start\na\nb\nc\nd\ne\nend\n")
	write("gone", "x")
	before := snap()
	write("example", "changed\na\nb\nc\nd\ne\nend\n")
	write("new", "agent")
	os.Remove(filepath.Join(dir, "gone"))
	after := snap()
	pairs := []Pair{{Before: before, After: after}}
	diff, err := s.Diff(before, "", "")
	if err != nil || !strings.Contains(diff, "+changed") {
		t.Fatal(diff, err)
	}
	write("example", "conflict\na\nb\nc\nd\ne\nend\n")
	if _, e := s.Restore(pairs, false); e == nil || read("new") != "agent" {
		t.Fatal("overwrote a conflicting edit")
	}
	write("example", "changed\na\nb\nc\nd\ne\nuser\n")
	write("other", "keep")
	if names, e := s.Restore(pairs, true); e != nil || len(names) != 3 || read("new") != "agent" {
		t.Fatal(names, e)
	}
	if names, e := s.Restore(pairs, false); e != nil || len(names) != 3 {
		t.Fatal(names, e)
	}
	if read("new") != "" || read("example") != "start\na\nb\nc\nd\ne\nuser\n" || read("other") != "keep" || read("gone") != "x" {
		t.Fatal("incorrect restore")
	}
}

func TestSnapshotSkipsNestedRepositories(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	nested := filepath.Join(dir, "-nested[1]")
	if out, err := exec.Command("git", "init", "-q", nested).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	s := New(dir)
	before, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "work"), filepath.Join(nested, "private")} {
		if err := os.WriteFile(p, []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	diff, err := s.Diff(before, after, "")
	if err != nil || !strings.Contains(diff, "work") || strings.Contains(diff, "nested") {
		t.Fatal(diff, err)
	}
	if _, err := s.Restore([]Pair{{Before: before, After: after}}, false); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(nested, "private"))
	if err != nil || string(b) != "new" {
		t.Fatal(string(b), err)
	}
}

func TestRestoreRequiresProofOfAbsence(t *testing.T) {
	for _, kind := range []string{"large", "ignored", "ignored-directory", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			dir := t.TempDir()
			s := New(dir)
			write := func(name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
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
			name := "original[1].txt"
			write("other", "before")
			switch kind {
			case "large":
				write(name, strings.Repeat("a", 1<<20+1))
			case "ignored":
				write(".gitignore", "*.txt\n")
				write(name, "keep")
			case "ignored-directory":
				if err := os.Mkdir(filepath.Join(dir, "cache"), 0700); err != nil {
					t.Fatal(err)
				}
				write(".gitignore", "cache/\n")
				name = "cache/" + name
				write(name, "keep")
			}
			before := snap()
			if kind == "legacy" {
				before, _, _ = strings.Cut(before, ":")
			}
			if strings.HasPrefix(kind, "ignored") {
				write(".gitignore", "# no longer ignored\n")
			} else {
				write(name, "keep")
			}
			write("other", "after")
			pairs := []Pair{{Before: before, After: snap()}}
			write("other", "later")
			pairs = append(pairs, Pair{Before: pairs[0].After, After: snap()})
			for _, preview := range []bool{true, false} {
				if _, err := s.Restore(pairs, preview); err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("expected protected path in error, got %v", err)
				}
				for file, want := range map[string]string{name: "keep", "other": "later"} {
					if b, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(b) != want {
						t.Fatalf("changed %s: %q, %v", file, b, err)
					}
				}
			}
		})
	}
}

func TestRestoreShowsBothSidesOfRename(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	s := New(dir)
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	if err := os.WriteFile(first, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(first, second); err != nil {
		t.Fatal(err)
	}
	after, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		paths, err := s.Restore([]Pair{{Before: before, After: after}}, preview)
		if err != nil || strings.Join(paths, ",") != "first,second" {
			t.Fatalf("preview=%t, paths=%v, err=%v", preview, paths, err)
		}
		if _, err := os.Stat(second); preview && err != nil || !preview && !os.IsNotExist(err) {
			t.Fatalf("unexpected rename result: preview=%t, err=%v", preview, err)
		}
	}
}
