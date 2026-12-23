package session

import "testing"

func TestBackgroundChargeBetweenCheckpoints(t *testing.T) {
	base := State{Known: true, Context: 999, Usage: Usage{Calls: 1, Input: 999, Cost: 0.01}}
	first := WorkerUsage{Usage: Usage{Calls: 1, Input: 50, Cost: 0.03}, Reasoning: 5}
	second := WorkerUsage{Usage: Usage{Calls: 1, Input: 100, MissingCache: true, Tools: 1}, Bash: 2, Unknown: true}
	s := Session{State: base}
	s.apply(metadata{Type: "model_call", WorkerDelta: &first})
	stale := s.State
	s.apply(metadata{Type: "model_call", WorkerDelta: &second})
	for _, kind := range []string{"tool_batch", "checkpoint", "finish"} {
		s.apply(metadata{Type: kind, State: &stale})
		m := s.State
		if m.Calls != 3 || m.Input != 1149 || m.Context != 999 || m.Known || !m.MissingCache || m.Cost != 0.04 || m.Tools != 1 || m.Bash != 2 || m.Reasoning != 5 || m.Workers.Calls != 2 {
			t.Fatal(kind, m)
		}
	}
}
