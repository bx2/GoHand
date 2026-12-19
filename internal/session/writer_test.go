package session

import (
	"errors"
	"os"
	"testing"

	"gohand/internal/files"
)

func TestWithWriterRefreshesAndReleases(t *testing.T) {
	s := newSession(t)
	if err := s.Append("checkpoint", Event{"state": State{Turn: 7}}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("edit cancelled")
	err := s.WithWriter(func(fresh Session) error {
		if fresh.State.Turn != 7 {
			t.Fatal("got cached state", fresh.State)
		}
		if err := s.WithWriter(func(Session) error { return nil }); !errors.Is(err, files.ErrBusy) {
			t.Fatalf("another writer entered: %v", err)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if err := s.EditTranscript(func(path string) error {
		if files.Text(path) != "{\"items\": []}\n" {
			t.Fatal("missing initial context")
		}
		if err := s.Remove(false); !errors.Is(err, files.ErrBusy) {
			t.Fatal("unprotected editor", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.File(HistoryFile)); err != nil {
		t.Fatal(err)
	}
	if err := s.WithWriter(func(Session) error { return stop }); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("used stale metadata after failed refresh", err)
	}
	if err := s.Remove(false); err != nil {
		t.Fatal("lock leaked or explicit removal required healthy log", err)
	}
}
