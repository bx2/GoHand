package session

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"gohand/internal/files"
)

func TestLiveTimeline(t *testing.T) {
	s := newSession(t)
	path := s.File(HistoryFile)
	var live LiveTimeline
	add := func(first Event, rest ...Event) {
		t.Helper()
		if err := appendEvent(path, first, rest...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantKept int) {
		t.Helper()
		got, kept, err := live.Refresh(s)
		if err != nil || kept != wantKept || !reflect.DeepEqual(got, s.Visible()) {
			t.Fatalf("kept %d, want %d; events %v, err %v", kept, wantKept, got, err)
		}
	}
	add(Event{"type": "user", "text": "first"}, Event{"type": "user", "text": "queued", "queued": true},
		Event{"type": "trace_request", "tail": strings.Repeat("legacy", 2000)})
	check(0)
	check(2)
	add(Event{"type": "rename", "title": "new title"}, Event{"type": "finish", "outcome": "interrupted"})
	check(2)
	add(Event{"type": "user", "text": "second"}, Event{"type": "assistant", "text": "old"})
	check(2)
	add(Event{"type": "rewind", "users": 1}, Event{"type": "user", "text": "replacement"},
		Event{"type": "finish", "outcome": "replied", "summary": "done", "state": State{Turn: 2}})
	check(2)
	check(4)
	if fresh, err := Open(s.Path); err != nil || fresh.Title != "new title" || fresh.State.Turn != 2 {
		t.Fatal("index could not advance after live reads", fresh, err)
	}

	// A torn last line isn't a safe boundary for a subsequent append.
	header, _, _ := strings.Cut(files.Text(path), "\n")
	if err := os.WriteFile(path, []byte(header+"\n"+`{"type":"user",`), 0600); err != nil {
		t.Fatal(err)
	}
	check(0)
	add(Event{"type": "user", "text": "one"})
	check(0)
	check(1)
	if err := files.Write(path, []byte(strings.Replace(files.Text(path), `"one"`, `"two"`, 1))); err != nil {
		t.Fatal(err)
	}
	check(0)
}
