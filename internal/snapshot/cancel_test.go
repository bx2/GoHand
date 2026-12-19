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
