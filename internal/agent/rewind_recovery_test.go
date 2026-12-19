package agent

import (
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestRewindOfRejectedEditKeepsRecovery(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("old answer")}, nil, []Item{say("recovery answer")}, nil, []Item{say("corrected answer")})
	submit(t, a, "original prompt")
	if err := files.Write(a.Session.File("transcript.json"), []byte(`{"items":[{"type":"bad_edit"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.AddContext("shared before rewind"); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "discarded turn")
	if len(*req) != 3 || !strings.Contains(obj.Compact((*req)[1]["input"]), "bad_edit") {
		t.Fatal("expected rejection and recovery")
	}
	if err := a.Rewind(1); err != nil {
		t.Fatal(err)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	result := resumed.Submit(t.Context(), Message{Text: "replacement prompt"}, false)
	if !result.OK() {
		t.Fatalf("after rewind: %s, requests=%d last-good=%s", result.Status, len(*req), files.Text(s.File(".last-good.json")))
	}
	if len(*req) != 5 {
		t.Fatal("expected to retry the pre-turn edit, then recover")
	}
	for _, raw := range []string{obj.Compact((*req)[4]["input"]), files.Text(s.File("transcript.json"))} {
		for _, want := range []string{"original prompt", "old answer", "shared before rewind", "replacement prompt"} {
			if strings.Count(raw, want) != 1 {
				t.Errorf("lost or duplicated %q: %s", want, raw)
			}
		}
		if strings.Contains(raw, "discarded turn") || strings.Contains(raw, "recovery answer") || strings.Contains(raw, "bad_edit") {
			t.Fatalf("rewound or unverified content in recovered transcript: %s", raw)
		}
	}
}
