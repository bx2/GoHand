package agent

import (
	"testing"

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
