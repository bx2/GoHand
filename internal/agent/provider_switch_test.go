package agent

import (
	"math"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func editForSwitch(t *testing.T, a *Agent) {
	t.Helper()
	if err := files.WriteJSON(a.Session.File(session.TranscriptFile), Item{"items": []Item{say("edited")}}); err != nil {
		t.Fatal(err)
	}
}

func TestProviderSwitchPreservesPendingEdit(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("accepted")})
	submit(t, a, "question")
	editForSwitch(t, a)
	old := a.Config
	chat := old
	chat.Provider = config.Chat
	edits := 0
	a.Notify = func(kind string, _ Item) {
		if kind == "context_edit" {
			edits++
			if a.Config.Provider != config.Chat || !a.Session.State.Pending {
				t.Error("edit published before switch")
			}
		}
	}
	// Switch again before any request accepts the edit.
	for _, c := range []config.Config{chat, old} {
		if err := a.SelectModel(c); err != nil {
			t.Fatal(err)
		}
		s, err := session.Open(a.Session.Path)
		if err != nil {
			t.Fatal(err)
		}
		resumed, err := New(s, c)
		if err != nil {
			t.Fatal(err)
		}
		if !s.State.Pending || obj.Compact(resumed.items) != obj.Compact([]Item{model.Assistant(c.Provider, "edited")}) {
			t.Fatal(s.State, resumed.items)
		}
		if !resumed.revert(&model.Failure{Status: 400}) || !strings.Contains(obj.Compact(resumed.items), obj.Compact(model.Assistant(c.Provider, "accepted"))) || strings.Contains(obj.Compact(resumed.items), `"edited"`) {
			t.Fatal(resumed.items)
		}
	}
	if edits != 1 {
		t.Fatal(edits)
	}
}

func TestProviderSwitchRollback(t *testing.T) {
	for _, stage := range []string{"config", "checkpoint"} {
		t.Run(stage, func(t *testing.T) {
			a, _ := conversation(t, nil, []Item{say("accepted")})
			submit(t, a, "question")
			editForSwitch(t, a)
			before := map[string]string{}
			for _, name := range []string{session.TranscriptFile, session.RecoveryFile, "config.json", session.HistoryFile} {
				before[name] = files.Text(a.Session.File(name))
			}
			items, hash, notes := obj.Compact(a.items), a.hash, obj.Compact(a.notes)
			a.Notify = func(kind string, _ Item) { t.Errorf("published %s on failure", kind) }
			c := a.Config
			c.Provider = config.Chat
			err := a.withWriter(func() error {
				// Fail JSON encoding after the preceding files have been replaced.
				bad := math.NaN()
				if stage == "config" {
					c.MaxCost = &bad
				} else {
					a.Session.State.Cost = bad
				}
				return a.update(c, true)
			})
			if err == nil || !strings.Contains(err.Error(), "NaN") {
				t.Fatal(err)
			}
			if a.Config.Provider != config.Responses || a.Session.State.Pending || a.hash != hash || obj.Compact(a.items) != items || obj.Compact(a.notes) != notes {
				t.Fatal("failed switch published staged context")
			}
			for name, want := range before {
				if files.Text(a.Session.File(name)) != want {
					t.Errorf("%s changed", name)
				}
			}
		})
	}
}

func TestBaseSwitchAndRewindStripReasoning(t *testing.T) {
	a, _ := conversation(t, nil)
	secret := Item{"type": "reasoning", "encrypted_content": "private"}
	a.items = []Item{secret, say("accepted")}
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	a.items = []Item{secret, say("edited")}
	a.Session.State.Pending = true
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	id, err := a.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	point, err := a.restoreContext(id)
	if err != nil || len(point.Items) != 2 || len(point.Recovery) != 2 {
		t.Fatal("same endpoint lost reasoning", point, err)
	}
	if err := files.WriteJSON(a.Session.File(".checkpoints/legacy"), Item{"provider": a.Config.Provider, "items": point.Items, "recovery": point.Recovery}); err != nil {
		t.Fatal(err)
	}
	legacy, err := a.restoreContext("legacy")
	if err != nil || len(legacy.Items) != 1 || len(legacy.Recovery) != 1 {
		t.Fatal("legacy checkpoint retained reasoning", legacy, err)
	}
	if err := a.Session.Append("user", Item{"text": "next", "checkpoint": id}); err != nil {
		t.Fatal(err)
	}
	c := a.Config
	c.Base = "https://other.invalid/v1"
	check := func() {
		t.Helper()
		good, err := a.recoveryContext(a.Session)
		if err != nil || !a.Session.State.Pending || obj.Compact(good) != obj.Compact([]Item{say("accepted")}) || obj.Compact(a.items) != obj.Compact([]Item{say("edited")}) {
			t.Fatal(a.items, good, err)
		}
	}
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	check()
	if err := a.Rewind(0); err != nil {
		t.Fatal(err)
	}
	check()
}
