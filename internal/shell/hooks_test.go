package shell

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestHookTimeoutWithInheritedStdin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hold")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	// Keep cat blocked on a separate input while it holds the hook's stdin.
	hold, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	done := make(chan string, 1)
	go func() { done <- runHook(t.Context(), dir, "cat hold; :", make([]byte, 2<<20), 1) }()
	select {
	case reason := <-done:
		if reason != "hook timed out after 1s" {
			t.Fatal(reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hook waited for a descendant to close stdin after timeout")
	}
}
