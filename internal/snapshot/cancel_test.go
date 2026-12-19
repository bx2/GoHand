package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCaptureDeadlineIncludesLock(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := New(t.TempDir())
	lock, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.CaptureContext(ctx); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked by snapshot lock")
	}
}

func TestMetadataKeepsExclusionsAndModesSeparate(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	s := New(dir)
	for _, name := range []string{"private", "untracked.pyc"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.Capture()
	if err != nil {
		t.Fatal(err)
	}
	_, excluded, modes := checkpoint(id)
	data, err := s.git("", "cat-file", "blob", excluded)
	if err != nil || data != "untracked.pyc\x00" {
		t.Fatal(err, data)
	}
	got, err := s.readModes(modes)
	if err != nil || len(got) != 1 || got["private"] != 0600 {
		t.Fatal(err, got)
	}
}

func TestCaptureResumesInterruptedInitialization(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(map[bool]string{false: "after init", true: "after old capture"}[indexed], func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			s := New(t.TempDir())
			if err := os.MkdirAll(filepath.Join(s.dir, "node_modules"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"source", "node_modules/dependency with\nnewline"} {
				if err := os.WriteFile(filepath.Join(s.dir, name), []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Git published HEAD but the turn stopped before GoHand installed
			// its exclusions or wrote the workdir marker.
			if err := os.MkdirAll(s.repo, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := s.git("", "init", "-q"); err != nil {
				t.Fatal(err)
			}
			if indexed {
				if _, err := s.git("", "add", "-A", "--", "."); err != nil {
					t.Fatal(err)
				}
			}
			id, err := s.Capture()
			if err != nil {
				t.Fatal(err)
			}
			tree, excluded, _ := checkpoint(id)
			if got, err := s.git("", "ls-tree", "-r", "--name-only", tree); err != nil || got != "source\n" {
				t.Errorf("unexpected captured files: %q, %v", got, err)
			}
			if got, err := s.git("", "cat-file", "blob", excluded); err != nil || got != "node_modules/\x00" {
				t.Errorf("unexpected exclusions: %q, %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(s.dir, "node_modules/dependency with\nnewline")); err != nil || string(got) != "original" {
				t.Errorf("repair changed a working file: %q, %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(s.repo, "workdir")); err != nil || string(got) != s.dir {
				t.Errorf("missing workdir: %q, %v", got, err)
			}
		})
	}
}
