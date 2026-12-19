package snapshot

import (
	"context"
	"errors"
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
