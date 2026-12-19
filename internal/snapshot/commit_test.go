package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
)

func TestRestoreCommitFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := New(dir)
	name := filepath.Join(dir, "tracked")
	created := filepath.Join(dir, "created")
	snap := func() string {
		t.Helper()
		id, err := s.Capture()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	write := func(path, text string) {
		t.Helper()
		if err := files.Write(path, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	write(name, "original\n")
	before := snap()
	write(name, "changed\n")
	write(created, "\x00binary")
	pairs := []Pair{{Before: before, After: snap()}}
	failed := errors.New("could not record restore")
	for _, externalEdit := range []bool{false, true} {
		_, err := s.Apply(pairs, nil, func() error {
			if files.Text(name) != "original\n" || files.Exists(created) {
				t.Fatal("commit ran before applying files")
			}
			if externalEdit {
				write(name, "someone else's changes\n")
			}
			return failed
		})
		if !errors.Is(err, failed) {
			t.Fatal("lost commit error", err)
		}
		if externalEdit {
			if files.Text(name) != "someone else's changes\n" || !strings.Contains(err.Error(), "rollback") {
				t.Fatal("rollback failed to protect or report external edit", err)
			}
		} else if err != failed || files.Text(name) != "changed\n" || files.Text(created) != "\x00binary" {
			t.Fatal("worktree did not roll back", err)
		}
	}
}

func TestRestoreCommitsAnEmptyPreviewOnlyWhenStillEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := New(dir)
	before, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "new")
	if err := os.WriteFile(file, []byte("text"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	pairs := []Pair{{Before: before, After: after}}
	var empty []string
	calls := 0
	commit := func() error { calls++; return nil }
	if _, err := s.Apply(pairs, &empty, commit); err == nil || calls != 0 || !files.Exists(file) {
		t.Fatal(err, calls)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(pairs, &empty, commit); err == nil || calls != 0 {
		t.Fatal("an absent new file is a conflict", err, calls)
	}
	unchanged := []Pair{{Before: before, After: before}}
	if _, err := s.Apply(unchanged, &empty, commit); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}
