package agent

import (
	"slices"
	"strings"
	"testing"

	"gohand/internal/obj"
)

func TestActorMessageDuringSettingsChange(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("task", "printf done")}, []Item{say("ok")})
	defer a.Close()
	enableLines(t, a, 0)
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "tool_start":
			if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Speed: "fast"}); err != nil {
				t.Fatal(err)
			}
			a.post("child", Item{"message": "child update"}, nil)
		case "settings":
			a.Queue(Message{Text: "more instructions"})
		case "model_call":
			if d.Int("turn") == 2 {
				view := a.activeView("root")
				if view == nil || view.config.Speed() != "fast" || !strings.Contains(obj.Compact(view.items), "more instructions") {
					t.Error("private snapshot predates the settings or input")
				}
			}
		}
	}
	submit(t, a, "first")
	a.Drain(t.Context())
	next := (*requests)[1]
	input := obj.Compact(next["input"])
	if next["service_tier"] != "fast" || !strings.Contains(input, "Running job") || strings.Count(input, "child update") != 1 || strings.Index(input, "more instructions") < strings.Index(input, "child update") {
		t.Fatal("command did not yield to ordered input on the new tier", next["service_tier"], input)
	}
	if !slices.Equal(a.Session.Prompts(), []string{"first", "more instructions"}) {
		t.Fatal("mail leaked into prompt history", a.Session.Prompts())
	}
}

func TestRejectedDraftDoesNotBlockActorMail(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	draft := a.Queue(Message{Text: "unconfirmed"})
	a.AcknowledgeSettings(true)
	if a.hasPending() || a.interruptCommand() || a.interruptWait(nil) {
		t.Fatal("a held draft interrupted a wait")
	}
	a.post("child", Item{"message": "check this"}, nil)
	if !a.hasPending() || !a.interruptCommand() || !a.interruptWait(nil) || a.pendingTokens(a.Config.Provider) == 0 {
		t.Fatal("held draft hid incoming mail")
	}
	if !a.addPendingInput(t.Context()) || a.hasPending() || !a.InputHeld() {
		t.Fatal("only mail should be delivered")
	}
	input := obj.Compact(a.Items())
	if strings.Contains(input, draft.Text) || strings.Count(input, "check this") != 1 {
		t.Fatal(input)
	}
	a.post("child", Item{"result": "done"}, &agentRun{id: "run"})
	a.AcknowledgeSettings(true)
	pending := a.TakePending()
	if len(pending) != 1 || pending[0].ID != draft.ID || !pending[0].Restore || !a.hasPending() || a.InputHeld() {
		t.Fatal("terminal must recover only the draft and leave the report queued", pending)
	}
}

func TestLateActorMailAfterWindowShrink(t *testing.T) {
	a, requests := conversation(t, nil, []Item{say("ok")})
	defer a.Close()
	a.guardShrink = true
	a.Session.State.Context = inputLimit(a.Config) // validation succeeded with no headroom left
	a.Session.State.Request = a.signature(a.Config)
	a.Session.State.Prefix = fingerprint(a.items)
	a.Session.State.Count = len(a.items)
	a.post("child", Item{"message": "late message"}, nil)
	if a.addPendingInput(t.Context()) || a.InputHeld() || len(a.TakePending()) != 0 {
		t.Fatal("oversized mail should neither force a summary nor become a draft")
	}
	// Draining the terminal inbox isn't a new model step. Deliver the
	// held mail when the user explicitly starts the next turn.
	if a.addPendingInput(t.Context()) || !a.hasPending() {
		t.Fatal("draining terminal input released or lost oversized mail")
	}
	submit(t, a, "continue")
	if a.hasPending() || len(*requests) != 1 || strings.Count(obj.Compact((*requests)[0]["input"]), "late message") != 1 {
		t.Fatal("mail was not delivered exactly once on the next turn")
	}
}

func TestLateShellHoldsDraftButNotActorMail(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	a.guardShrink = true
	a.Session.State.Context = inputLimit(a.Config) - 1000
	a.Session.State.Request = a.signature(a.Config)
	a.Session.State.Prefix = fingerprint(a.items)
	a.Session.State.Count = len(a.items)
	a.QueueShell(ShellOutput{Command: "cmd", Output: strings.Repeat("word ", 2000)})
	a.Queue(Message{Text: "unsent draft"})
	a.post("child", Item{"message": "child update"}, nil)
	if !a.addPendingInput(t.Context()) || !a.InputHeld() {
		t.Fatal("late shell output did not hold terminal input separately from agent mail")
	}
	input := obj.Compact(a.Items())
	if strings.Count(input, "child update") != 1 || strings.Contains(input, "word word") || strings.Contains(input, "unsent draft") {
		t.Fatal("delivered the wrong input")
	}
	pending := a.TakePending()
	if len(pending) != 2 || pending[0].Shell == nil || !pending[0].OverBudget || !pending[1].Restore || !pending[1].isPrompt() {
		t.Fatal("terminal did not recover its draft and shared output")
	}
}

func TestLoginRetiresWorkersWithoutSavingTemporarySpeed(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("ok")})
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "first")
	if len(a.Workers()) == 0 {
		t.Fatal("missing standby")
	}
	if err := a.Config.OverrideSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	c := a.Config
	c.Auth = "api_key"
	if err := a.UpdateAuth(c); err != nil {
		t.Fatal(err)
	}
	saved, err := a.Session.Config()
	if err != nil || saved.Auth != c.Auth || saved.Speed() != "standard" || a.Config.Speed() != "fast" || len(a.Workers()) != 0 {
		t.Fatal("login retained a stale worker or persisted a temporary tier", err, saved.Auth, saved.Speed(), a.Config.Speed(), len(a.Workers()))
	}
}

func TestWindowCheckIncludesUpcomingStandbyTools(t *testing.T) {
	first, requests := conversation(t, Item{"context_window": 500000}, []Item{say("ok")})
	defer first.Close()
	if err := first.EnableActors(0); err != nil {
		t.Fatal(err)
	}
	submit(t, first, strings.Repeat("a", 100000))
	// The previous provider measurement fits; estimating the history with
	// a different tool list plus the queued prompt exceeds the new limit.
	for _, standbys := range []int{3, 0} {
		a, err := New(first.Session, first.Config)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		if err := a.EnableActors(standbys); err != nil {
			t.Fatal(err)
		}
		a.Queue(Message{Text: strings.Repeat("b", 100000)})
		if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "60000"}); err != nil {
			t.Fatal(err)
		}
		r := a.FinishSettings()
		a.AcknowledgeSettings(r.Err != nil)
		pending := a.TakePending()
		if len(pending) != 1 || len(*requests) != 1 || len(a.Workers()) != 0 {
			t.Fatal("validation must not run a model or prepare workers")
		}
		if standbys > 0 {
			if r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") || a.Config.Window != 500000 || !pending[0].Restore {
				t.Fatal("accepted reduction with a stale tool list", r.Err, a.Config.Window, pending[0].Restore)
			}
		} else if r.Err != nil || a.Config.Window != 60000 || pending[0].Restore {
			t.Fatal("unchanged tool list should retain measured usage", r.Err)
		}
	}
}
