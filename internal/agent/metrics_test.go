package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gohand/internal/session"
)

func TestResponseStatsRoundTrip(t *testing.T) {
	a, _ := conversation(t, Item{"reasoning_effort": "medium"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(e Item) {
			raw, err := json.Marshal(e)
			if err != nil {
				t.Error(err)
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		emit(Item{"type": "response.created"})
		emit(Item{"type": "response.output_text.delta", "delta": " \n"})
		emit(Item{"type": "response.output_item.added", "item": Item{"type": "function_call", "name": "bash", "id": "test"}})
		emit(Item{"type": "response.output_text.delta", "delta": "ready"})
		emit(Item{"type": "response.completed", "response": Item{"status": "completed", "output": []Item{say("ready")}, "usage": Item{"input_tokens": 2048, "input_tokens_details": Item{"cached_tokens": 1536}, "output_tokens": 2}}})
	}))
	defer srv.Close()
	c := a.Config
	c.Base = srv.URL
	if err := a.Update(c); err != nil {
		t.Fatal(err)
	}
	var live session.ResponseStats
	a.Notify = func(k string, d Item) {
		if k == "usage" {
			live = d["last_response"].(session.ResponseStats)
		}
	}
	submit(t, a, "question")
	got := a.Session.State.LastResponse
	if got != live || got.Input != 2048 || got.Cached != 1536 || !got.CacheReported || got.FirstPreviewMS <= 0 || got.FirstPreviewMS > got.FirstTextMS || got.DurationMS < got.FirstTextMS || got.Attempts != 1 {
		t.Fatalf("response %+v, notification %+v", got, live)
	}
	saved, err := session.Open(a.Session.Path)
	if err != nil || saved.State.LastResponse != got {
		t.Fatal(err, saved.State.LastResponse)
	}
	events, err := saved.Events()
	if err != nil {
		t.Fatal(err)
	}
	var call Item
	for _, ev := range events {
		if ev.String("type") == "model_call" {
			call = ev
		}
	}
	if call.String("reasoning_effort") != "medium" || call.Int("duration_ms") != int(got.DurationMS) || call.Int("first_text_ms") != int(got.FirstTextMS) || call.Int("first_preview_ms") != int(got.FirstPreviewMS) || call.Int("cached_tokens") != 1536 {
		t.Fatal(call)
	}
	if err := a.Rewind(0); err != nil || a.Session.State.LastResponse != (session.ResponseStats{}) || a.Session.State.Cached != 1536 {
		t.Fatal(err, a.Session.State)
	}
}

func TestResponseTimerRetriesAndSteering(t *testing.T) {
	timer := responseTimer{start: time.Now().Add(-time.Second)}
	timer.observe("attempt", nil)
	timer.observe("response.output_text.delta", Item{"delta": "discarded"})
	timer.observe("attempt", nil)
	timer.observe("response.created", nil)
	timer.observe("response.output_text.delta", Item{"delta": "  "})
	timer.observe("response.reasoning_summary_text.delta", Item{"delta": "reasoning"})
	timer.observe("tool_preview", nil)
	firstPreview := timer.current.FirstPreviewMS
	timer.start = timer.start.Add(-time.Second)
	timer.observe("tool_preview", nil)
	timer.observe("response.completed", nil)
	timer.observe("response.created", nil)
	timer.observe("response.output_text.delta", Item{"delta": "new"})
	timer.observe("response.completed", nil)
	timer.start = time.Time{}
	first, last := timer.next(), timer.next()
	if first.FirstPreviewMS != firstPreview || firstPreview < 1000 || first.FirstTextMS != 0 || first.Attempts != 2 || first.DurationMS < 2000 || last.FirstPreviewMS != 0 || last.FirstTextMS < 1 || last.DurationMS < last.FirstTextMS || last.Attempts != 1 {
		t.Fatal(first, last)
	}
	if timer.next() != (session.ResponseStats{}) {
		t.Fatal("timer leaked to next call")
	}
}

func TestCacheCounterAvailability(t *testing.T) {
	a, _ := conversation(t, nil)
	for _, tc := range []struct {
		counter any
		known   bool
	}{{nil, false}, {0, true}, {123, true}, {-1, false}, {2049, false}, {1.25, false}, {"0", false}} {
		a.account(Item{"input_tokens": 2048, "input_tokens_details": Item{"cached_tokens": tc.counter}, "output_tokens": 10}, "")
		if r := a.Session.State.LastResponse; r.CacheReported != tc.known || (!tc.known && r.Cached != 0) {
			t.Fatal(tc, r)
		}
	}
	a.account(Item{"input_tokens": 512, "input_tokens_details": Item{"cached_tokens": 0}, "output_tokens": 10}, "")
	if !a.Session.State.MissingCache || !a.Session.State.LastResponse.CacheReported || !a.Session.State.UsageFields().Bool("missing_cache") {
		t.Fatal(a.Session.State)
	}
	if a.Session.State.Cached != 123 {
		t.Fatal(a.Session.State)
	}
}
