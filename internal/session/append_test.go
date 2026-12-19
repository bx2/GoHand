package session

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"

	"gohand/internal/files"
)

// A short batch write can include the entire undo line. Use a child for the
// file size limit so the test cannot interfere with other writes in the suite.
func TestShortRewindAppend(t *testing.T) {
	if os.Getenv("GOHAND_SHORT_APPEND_TEST") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestShortRewindAppend$")
		cmd.Env = append(os.Environ(), "GOHAND_SHORT_APPEND_TEST=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	s := newSession(t)
	path := s.File(HistoryFile)
	before := files.Text(path)
	signal.Ignore(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	limit.Cur = uint64(len(before) + 128)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRewind(0, true); err == nil {
		t.Fatal("expected short append")
	}
	if got := files.Text(path); got != before {
		t.Fatalf("failed append changed log: %d → %d bytes", len(before), len(got))
	}
}
