package session

import (
	"slices"
	"testing"
)

// Include records without timestamps to exercise older logs, and a fork marker:
// a branch inherits the parent's input history, not its trace deltas.
func TestHistoryAcrossReplacements(t *testing.T) {
	s := newSession(t)
	for _, e := range []Event{
		{"type": "user", "context_only": true, "text": "before"},
		{"type": "user", "text": "A"}, {"type": "user", "queued": true, "text": "A1"},
		{"type": "snapshot", "label": "A"}, {"type": "finish", "outcome": "interrupted"},
		{"type": "user", "text": "B"}, {"type": "assistant", "text": "old"},
		{"type": "rewind", "users": 1, "index": 1}, {"type": "fork"},
		{"type": "user", "text": "C"}, {"type": "user", "context_only": true, "text": "extra"},
		{"type": "user", "text": "D"}, {"type": "user", "queued": true, "text": "D1"},
		{"type": "rewind", "users": 2, "index": 2},
		{"type": "user", "text": "E"}, {"type": "assistant", "text": "kept"},
		{"type": "finish", "outcome": "replied", "summary": "done", "state": State{Turn: 7}},
		{"type": "undo", "index": 0},
	} {
		if err := appendEvent(s.File(HistoryFile), e); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Prompts(); !slices.Equal(got, []string{"A", "A1", "C", "E"}) {
		t.Fatal(got)
	}
	var visible []string
	for _, e := range s.Visible() {
		if e.String("type") == "finish" {
			if e["state"] != nil || e.String("summary") != "done" {
				t.Fatal(e)
			}
			continue
		}
		visible = append(visible, e.String("text"))
	}
	if !slices.Equal(visible, []string{"before", "A", "A1", "C", "extra", "E", "kept"}) {
		t.Fatal(visible)
	}
}

func TestTopicHistoryUsesLastForkAndSurvivesRewind(t *testing.T) {
	s := newSession(t)
	for _, e := range []Event{
		{"type": "user", "text": "parent"}, {"type": "assistant", "text": "first"},
		{"type": "fork"}, {"type": "user", "text": "child"}, {"type": "assistant", "text": "second"},
		{"type": "fork"}, {"type": "user", "text": "removed"},
		{"type": "rewind", "users": 2}, {"type": "user", "text": "local"}, {"type": "assistant", "text": "third"},
	} {
		if err := appendEvent(s.File(HistoryFile), e); err != nil {
			t.Fatal(err)
		}
	}
	events, prompts, base := s.TopicHistory()
	if len(events) != 2 || events[0].String("text") != "local" || !slices.Equal(prompts, []string{"local"}) || base != 2 {
		t.Fatal(events, prompts, base)
	}
	if got := s.Prompts(); !slices.Equal(got, []string{"parent", "child", "local"}) {
		t.Fatal(got)
	}
}
