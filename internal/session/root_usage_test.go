package session

import "testing"

func TestUncheckpointedModelUsage(t *testing.T) {
	s := newSession(t)
	appendRow := func(kind string, data Event) {
		t.Helper()
		if err := s.Append(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	reopen := func() State {
		t.Helper()
		fresh, err := Open(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		return fresh.State
	}
	base := State{Known: true, Turn: 1, Usage: Usage{Calls: 1, Input: 100, Cost: .1}}
	appendRow("checkpoint", Event{"state": base})
	reopen()
	appendRow("model_call", Event{"input_tokens": 30, "cached_tokens": 7, "cache_write_tokens": 5, "output_tokens": 4, "reasoning_tokens": 2, "cost_usd": .2})
	worker := WorkerUsage{Usage: Usage{Calls: 1, Input: 9, Cost: .05}}
	appendRow("model_call", Event{"input_tokens": 9, "cost_usd": .05, "worker_delta": worker})
	got := reopen()
	want := Usage{Calls: 3, Input: 139, Cached: 7, Written: 5, Output: 4, Cost: .35}
	if got.Usage != want || got.Workers != worker || !got.Known || got.Reasoning != 2 {
		t.Fatalf("charges after interruption: %+v", got)
	}
	appendRow("checkpoint", Event{"state": got})
	appendRow("model_call", Event{"cost_usd": 0, "purpose": "compaction"})
	if m := reopen(); m.Calls != 4 || m.Cost != want.Cost || !m.Known {
		t.Fatalf("charges after checkpoint and free call: %+v", m)
	}
	appendRow("model_call", Event{"input_tokens": 2, "output_tokens": nil, "missing_cache": true, "missing_tokens": true, "cost_usd": nil})
	if m := reopen(); m.Calls != 5 || m.Input != 141 || m.Cost != want.Cost || m.Known || !m.MissingCache || !m.MissingTokens {
		t.Fatalf("missing usage on restart: %+v", m)
	}
}
