package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gohand/internal/files"
)

func TestIncrementalHistory(t *testing.T) {
	s := newSession(t)
	appendTo := func(kind string, data Event) {
		t.Helper()
		if err := s.Append(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	open := func() Session {
		t.Helper()
		fresh, err := Open(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		return fresh
	}
	header := files.Text(s.File(HistoryFile))
	appendTo("user", Event{"text": "first"})
	appendTo("model_call", Event{"model": "older", "input_tokens": 15})
	appendTo("checkpoint", Event{"state": State{Turn: 1, Usage: Usage{Input: 15}, Known: true, Hash: "one"}})
	first := open()
	if first.Title != "first" || first.State.Input != 15 {
		t.Fatal(first)
	}
	cache := s.File("metadata.json")
	info, err := os.Stat(cache)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private cache", err)
	}
	appendTo("auto_title", Event{"title": "first automatic title"})
	appendTo("model_call", Event{"model": "newer", "input_tokens": 23, "cost_usd": 0})
	appendTo("checkpoint", Event{"state": State{Turn: 2, Usage: Usage{Input: 38}, Known: true, Hash: "two"}})
	if err := first.WithWriter(func(next Session) error {
		if next.Title != "first automatic title" || next.State.Hash != "two" || next.State.Input != 38 {
			t.Fatal("writer missed appended state", next)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	appendTo("rename", Event{"title": "manual"})
	appendTo("auto_title", Event{"title": "ignored"})
	if fresh := open(); fresh.Title != "manual" || fresh.State.Turn != 2 {
		t.Fatal(fresh)
	}
	var models []string
	if err := first.ModelCalls(time.Time{}, func(m string, u Usage, known bool) {
		models = append(models, m)
		if u.Calls != 1 || known != (m == "newer") {
			t.Fatal("lost free/unknown distinction", m, u)
		}
	}); err != nil || !slices.Equal(models, []string{"older", "newer"}) {
		t.Fatal(models, err)
	}
	appendTo("fork", Event{"state": State{Turn: 2, Usage: Usage{Input: 38}}, "status": "idle"})
	appendTo("model_call", Event{"model": "fork", "input_tokens": 5, "cost_usd": .01})
	appendTo("rewind", Event{"users": 0})
	models = nil
	if err := open().ModelCalls(time.Time{}, func(m string, u Usage, known bool) {
		models = append(models, m)
		if !known || u.Cost != .01 {
			t.Fatal(u)
		}
	}); err != nil || !slices.Equal(models, []string{"fork"}) {
		t.Fatal(models, err)
	}
	if first.Title != "first" || first.State.Turn != 1 {
		t.Fatal("modified a previous snapshot")
	}
	for _, damage := range []string{"broken JSON", strings.ReplaceAll(files.Text(cache), "manual", "edited")} {
		if err := files.Write(cache, []byte(damage)); err != nil {
			t.Fatal(err)
		}
		if fresh := open(); fresh.Title != "manual" || fresh.State.Turn != 2 {
			t.Fatal("used damaged index", fresh)
		}
	}
	// An old snapshot must never hide replacement, truncation, or a torn entry.
	if err := files.Write(s.File(HistoryFile), []byte(header)); err != nil {
		t.Fatal(err)
	}
	appendTo("user", Event{"text": "replacement"})
	appendTo("assistant", Event{"text": strings.Repeat("w", 9000)})
	if fresh := open(); fresh.Title != "replacement" || fresh.State.Turn != 0 {
		t.Fatal("reused a replaced file", fresh)
	}
	if err := os.WriteFile(s.File(HistoryFile), []byte(header+`{"type":"user",`), 0600); err != nil {
		t.Fatal(err)
	}
	if fresh := open(); !fresh.Empty() {
		t.Fatal("lost truncation", fresh)
	}
	appendTo("user", Event{"text": "survived"})
	if fresh := open(); fresh.Title != "survived" || len(fresh.Visible()) != 1 {
		t.Fatal(fresh)
	}
}

func TestLegacyTraceTimeline(t *testing.T) {
	s := newSession(t)
	body := strings.Repeat("private trace data ", 32000)
	for i := range 3 {
		if err := s.Append("user", Event{"text": string(rune('a' + i))}); err != nil {
			t.Fatal(err)
		}
		if err := appendEvent(s.File(HistoryFile), s.record("trace_request", Event{"key": "input", "sha256": "last", "tail": []Event{{"content": body}}})); err != nil {
			t.Fatal(err)
		}
	}
	before := files.Text(s.File(HistoryFile))
	fresh, err := Open(s.Path)
	if err != nil || fresh.LastRequest != "last" {
		t.Fatal(err)
	}
	if err := s.Append("rewind", Event{"users": 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("user", Event{"text": "fourth"}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []Session{fresh, s} {
		visible, got := v.VisibleWithPrompts()
		if len(visible) != 3 || !slices.Equal(got, []string{"a", "b", "fourth"}) {
			t.Fatal("stale timeline", got)
		}
	}
	if !strings.HasPrefix(files.Text(s.File(HistoryFile)), before) {
		t.Fatal("rewrote history")
	}
	if size, err := os.Stat(s.File("metadata.json")); err != nil || size.Size() > 8192 {
		t.Fatal("no compact metadata", err)
	}
	if events, err := fresh.Events(); err != nil || len(events) != 9 || events[2].Objects("tail")[0].String("content") != body {
		t.Fatal("lost trace", err)
	}
	// Appending beyond the old size after rewriting the same inode isn't an append.
	header, _, _ := strings.Cut(before, "\n")
	replacement := header + "\n" + `{"type":"user","text":"new"}` + "\n" + strings.Repeat("\n", len(before))
	if err := os.WriteFile(s.File(HistoryFile), []byte(replacement), 0600); err != nil {
		t.Fatal(err)
	}
	if err := fresh.WithWriter(func(next Session) error {
		if next.LastRequest != "" || next.Title != "new" {
			t.Fatal("missed rewritten file", next)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestListPrefiltersAndReadOnlyFallback(t *testing.T) {
	s := newSession(t)
	if err := s.Append("user", Event{"text": "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(List(t.TempDir(), false)) != 0 || files.Exists(s.File("metadata.json")) {
		t.Fatal("indexed an unrelated project")
	}
	dest := filepath.Join(t.TempDir(), "target")
	if err := os.Symlink(dest, s.File("metadata.json")); err != nil {
		t.Fatal(err)
	}
	if got := List(s.Dir, true); len(got) != 1 || got[0].Title != "hi" || files.Exists(dest) {
		t.Fatal("expected fallback", got)
	}
}

func TestConcurrentIndexReaders(t *testing.T) {
	s := newSession(t)
	if err := s.Append("user", Event{"text": "original"}); err != nil {
		t.Fatal(err)
	}
	base, err := Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	// The UI and a stats reader may share the same starting snapshot. The
	// writer can append between reads; both rows of each append belong to it.
	const turns = 12
	start := make(chan struct{})
	var readers sync.WaitGroup
	for range 3 {
		readers.Go(func() {
			<-start
			for range 5 {
				fresh, err := base.refresh("", false)
				if err != nil {
					t.Error(err)
					return
				}
				if len(fresh.index.Calls) != fresh.State.Turn {
					t.Error("observed only part of an append")
				}
			}
		})
	}
	close(start)
	for n := 1; n <= turns; n++ {
		if err := appendEvent(s.File(HistoryFile), s.record("model_call", Event{"input_tokens": n}), s.record("checkpoint", Event{"state": State{Turn: n}})); err != nil {
			t.Fatal(err)
		}
	}
	readers.Wait()
	if base.State.Turn != 0 || len(base.index.Calls) != 0 {
		t.Fatal("mutated a shared snapshot")
	}
	for range 2 {
		fresh, err := Open(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		err = fresh.ModelCalls(time.Time{}, func(_ string, u Usage, _ bool) {
			calls++
			if u.Input != calls {
				t.Error("charges out of order")
			}
		})
		if err != nil || calls != turns || fresh.State.Turn != turns {
			t.Fatalf("stale after concurrent updates: calls=%d turn=%d err=%v", calls, fresh.State.Turn, err)
		}
		if err := os.Remove(s.File(indexFile)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestModelCallIndexCutoff(t *testing.T) {
	s := newSession(t)
	at := time.Unix(12345, 500)
	for _, d := range []time.Duration{0, -time.Second, -1, 1} {
		if err := appendEvent(s.File(HistoryFile), Event{"type": "model_call", "timestamp": at.Add(d), "model": "test"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		fresh, err := Open(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		if err = fresh.ModelCalls(at, func(string, Usage, bool) { calls++ }); err != nil || calls != 2 {
			t.Fatal(err, calls)
		}
	}
}

func TestDelayedModelCallCutoff(t *testing.T) {
	s := newSession(t)
	cutoff := time.Now().Add(time.Hour)
	later := cutoff.Add(time.Second)
	if err := s.AppendModelCall(Event{"model": "foreground"}, 3, later); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendModelCall(Event{"model": "summary"}, 2, cutoff.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	fresh, err := Open(s.Path)
	if err != nil || !fresh.Updated.Equal(later) {
		t.Fatal(fresh.Updated, err)
	}
	var got []string
	err = fresh.ModelCalls(cutoff, func(name string, _ Usage, _ bool) { got = append(got, name) })
	if err != nil || !slices.Equal(got, []string{"foreground"}) {
		t.Fatal(got, err)
	}
}
