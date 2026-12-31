package agent

import (
	"testing"
	"time"

	"gohand/internal/session"
)

func TestResumeEnforcesUncheckpointedCost(t *testing.T) {
	a, requests := conversation(t, Item{"max_cost_usd": .01}, []Item{say("over cap")})
	defer a.Close()
	if err := a.beginTurn(Turn{Message: Message{Text: "first"}}); err != nil {
		t.Fatal(err)
	}
	// The charge is durable before the response's transcript checkpoint.
	a.account(Item{"input_tokens": 5, "output_tokens": 2, "cost_usd": .01}, "")
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	result := b.Submit(t.Context(), Message{Text: "resume"}, false)
	if result.Status != "stopped_max_cost" || len(*requests) != 0 {
		t.Fatalf("resume: %+v, requests: %d", result, len(*requests))
	}
}

func TestResumePreservesRoundedModelCost(t *testing.T) {
	a, _ := conversation(t, Item{"max_cost_usd": .000002})
	defer a.Close()
	if err := a.beginTurn(Turn{Message: Message{Text: "first"}}); err != nil {
		t.Fatal(err)
	}
	for _, cost := range []float64{.000001, .0000005} {
		a.account(Item{"input_tokens": 1, "output_tokens": 1, "cost_usd": cost}, "")
	}
	if a.costStop() == "" {
		t.Fatal("expected to reach the live cost ceiling")
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	var logged float64
	if err := s.ModelCalls(time.Time{}, func(_ string, usage session.Usage, known bool) {
		if !known {
			t.Fatal("expected a known price")
		}
		logged += usage.Cost
	}); err != nil {
		t.Fatal(err)
	}
	if s.State.Cost != a.Session.State.Cost || s.State.Cost != logged || logged != .000002 {
		t.Fatalf("live cost %g, resumed cost %g, logged %g", a.Session.State.Cost, s.State.Cost, logged)
	}
}
