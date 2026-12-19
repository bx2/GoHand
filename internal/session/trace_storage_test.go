package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
)

func TestTraceStorageMixedFormats(t *testing.T) {
	s := newSession(t)
	var r Recorder
	body := Event{"model": "test", "input": []Event{{"role": "user", "content": "original"}}}
	first := r.Request(s.Path, body)
	if err := appendEvent(s.File(HistoryFile), s.record("trace_request", first), s.record("trace_response", Event{"status": "completed"})); err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("later request content ", 4096)
	body["input"] = append(body.Objects("input"), Event{"role": "assistant", "content": payload})
	next := r.Request(s.Path, body)
	if err := s.Append("trace_request", next); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("trace_response", Event{"status": "completed"}); err != nil {
		t.Fatal(err)
	}
	log := files.Text(s.File(HistoryFile))
	if strings.Contains(log, payload) || !strings.Contains(log, "original") {
		t.Fatal("wrong data in the history log")
	}
	events, err := s.Events()
	if err != nil || events[3].Objects("tail")[0].String("content") != payload {
		t.Fatal("failed to restore event", err)
	}
	n := 0
	_, err = s.WalkTrace(func(e TraceEntry) {
		n++
		if !e.Verified() || e.Length != n || e.Prefix != n-1 || e.Status != "completed" {
			t.Error("broken delta", n)
		}
	})
	if n != 2 || err != nil {
		t.Fatal("mixed trace failed", n, err)
	}
	current, err := Open(s.Path)
	if err != nil || current.LastRequest != next["sha256"] {
		t.Fatal("lost last request", err)
	}
	paths, err := os.ReadDir(s.File("traces"))
	if err != nil || len(paths) != 1 {
		t.Fatal(err, len(paths))
	}
	file := filepath.Join(s.File("traces"), paths[0].Name())
	if err := os.WriteFile(file, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WalkTrace(func(TraceEntry) {}); err == nil {
		t.Fatal("accepted modified trace")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WalkTrace(func(TraceEntry) {}); err == nil {
		t.Fatal("ignored missing trace")
	}
	if _, err := Open(s.Path); err != nil {
		t.Fatal("missing diagnostic broke session open", err)
	}
	if _, err := s.Fork(); err != nil {
		t.Fatal("fork needs no traces", err)
	}
}

func TestTraceStorageDoesNotFollowLinks(t *testing.T) {
	s := newSession(t)
	other := t.TempDir()
	if err := os.Symlink(other, s.File("traces")); err != nil {
		t.Fatal(err)
	}
	var r Recorder
	if err := s.Append("trace_request", r.Request(s.Path, Event{"input": []Event{{"content": "test"}}})); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(other)
	if err != nil || len(entries) != 0 {
		t.Fatal("wrote through symlink", err)
	}
	n := 0
	if _, err := s.WalkTrace(func(e TraceEntry) {
		if e.Verified() {
			n++
		}
	}); err != nil || n != 1 {
		t.Fatal("missing inline fallback", n, err)
	}
	if err := appendEvent(s.File(HistoryFile), Event{"type": "trace_request", "payload_sha256": "../file"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Events(); err == nil {
		t.Fatal("accepted invalid reference")
	}
}

func TestTraceListingWithoutPayload(t *testing.T) {
	s := newSession(t)
	var r Recorder
	for i := 1; i <= 2; i++ {
		items := []Event{{"role": "user", "content": "first"}, {"role": "assistant", "content": "reply"}}
		if err := s.Append("trace_request", r.Request(s.Path, Event{"input": items[:i]})); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(s.File("traces")); err != nil {
		t.Fatal(err)
	}
	n := 0
	_, err := s.ListTrace(func(e TraceEntry) {
		n++
		if e.Length != n || e.Prefix != n-1 || e.Body() != nil {
			t.Error(e)
		}
	})
	if n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if _, err = s.WalkTrace(func(TraceEntry) {}); err == nil {
		t.Fatal("missing body accepted")
	}
}
