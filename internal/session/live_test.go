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

func TestJobHistory(t *testing.T) {
	for _, early := range []bool{false, true} {
		s := newSession(t)
		var live LiveTimeline
		add := func(kind string, fields Event) {
			t.Helper()
			if err := s.Append(kind, fields); err != nil {
				t.Fatal(err)
			}
		}
		add("user", Event{"text": "build"})
		add("tool_call", Event{"id": "batch", "name": "parallel"})
		receipt := Event{"id": "batch", "name": "parallel", "job_id": "abc", "result": "Running job abc"}
		done := Event{"id": "batch", "job_id": "abc", "result": "combined", "results": []Event{{"result": "failed"}, {"result": "ok"}}}
		if early {
			add("job_result", done)
		} else {
			add("tool_result", receipt)
		}
		if _, _, err := live.Refresh(s); err != nil {
			t.Fatal(err)
		}
		if early {
			add("tool_result", receipt)
		} else {
			add("job_result", done)
		}
		got, kept, err := live.Refresh(s)
		if err != nil || kept != 2 || len(got) != 3 || !reflect.DeepEqual(got, s.Visible()) {
			t.Fatal(kept, got, err)
		}
		result := got[2]
		if result["job_id"] != nil || result["id"] != "batch" || result["result"] != "combined" || len(result.Objects("results")) != 2 {
			t.Fatal(result)
		}
		add("user", Event{"text": "next"})
		add("tool_result", receipt)
		if _, _, err := live.Refresh(s); err != nil {
			t.Fatal(err)
		}
		add("rewind", Event{"users": 1})
		add("assistant", Event{"text": "replacement"})
		add("job_result", done)
		got, kept, err = live.Refresh(s)
		if err != nil || kept != 3 || len(got) != 4 || got[3]["result"] != nil || !reflect.DeepEqual(got, s.Visible()) {
			t.Fatal(kept, got, err)
		}
	}
}

func TestJobResultOutsideModelRecovery(t *testing.T) {
	s := newSession(t)
	if err := appendEvent(s.File(HistoryFile), Event{"type": "tool_batch", "items": []Event{{"type": "function_call"}}},
		Event{"type": "tool_call", "id": "cmd", "name": "bash"}, Event{"type": "job_handoff", "id": "cmd", "name": "bash", "job_id": "j"},
		Event{"type": "interrupt"}, Event{"type": "job_result", "id": "cmd", "job_id": "j", "result": "finished"}); err != nil {
		t.Fatal(err)
	}
	fresh, err := Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.Visible(); len(got) != 3 || got[1]["type"] != "tool_result" || got[1]["result"] != "finished" {
		t.Fatal(got)
	}
	if got, _, err := fresh.ToolProgress("openai-responses"); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
}
