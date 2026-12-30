package agent

import (
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func reminderCall(id, name string, args Item) Item {
	return Item{"type": "function_call", "name": name, "call_id": id, "arguments": obj.Compact(args)}
}

func TestReminderResumeAndReschedule(t *testing.T) {
	args := Item{"key": "run", "after_s": 300, "message": "check experiment"}
	a, req := conversation(t, nil,
		[]Item{reminderCall("1", "remind_self", args)}, []Item{say("started")},
		[]Item{reminderCall("2", "remind_self", args), reminderCall("3", "end_turn_silently", Item{})},
		[]Item{say("finished")})
	defer a.Close()
	submit(t, a, "monitor")
	if len(a.Session.State.Reminders) != 1 || a.Session.State.Due(time.Now()) {
		t.Fatal(a.Session.State)
	}
	fork, err := a.Session.Fork()
	if err != nil || len(fork.State.Reminders) != 0 {
		t.Fatal(err, fork.State)
	}
	// Move the persisted deadline to the past without sleeping.
	due := func(a *Agent) {
		a.Session.State.Reminders[0].At = time.Now().Add(-time.Hour)
		if err := a.saveStatus("idle"); err != nil {
			t.Fatal(err)
		}
	}
	due(a)
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.Terminal = true
	check := Turn{Reminders: true}
	if got := other.RunTurn(t.Context(), check); got.Status != "silent" || len(other.Session.State.Reminders) != 1 || other.Session.State.Due(time.Now()) {
		t.Fatal(got, other.Session.State)
	}
	if !strings.Contains(obj.Compact((*req)[2]["input"]), "[self-reminder") {
		t.Fatal("missing automatic input")
	}
	if got := a.RunTurn(t.Context(), check); got.Status != "silent" || len(*req) != 3 {
		t.Fatal("stale wake", got)
	}
	due(other)
	if got := other.RunTurn(t.Context(), check); got.Summary != "finished" || len(other.Session.State.Reminders) != 0 {
		t.Fatal(got)
	}
	timeline, err := other.Session.Timeline()
	if err != nil || len(timeline.Turns) != 1 {
		t.Fatal(err, timeline.Turns)
	}
}

func TestReminderSafety(t *testing.T) {
	a, _ := conversation(t, nil, []Item{reminderCall("1", "end_turn_silently", Item{})}, []Item{say("answer")})
	defer a.Close()
	if got := a.Submit(t.Context(), Message{Text: "question"}, false); got.Summary != "answer" {
		t.Fatal(got)
	}
	args := Item{"key": "run", "after_s": 1.5, "message": "follow up"}
	a.schedule(args)
	if len(a.Session.State.Reminders) != 0 {
		t.Fatal("accepted fractional delay")
	}
	args["after_s"] = 60
	a.schedule(args)
	a.schedule(args)
	if len(a.Session.State.Reminders) != 1 {
		t.Fatal("duplicate reminder")
	}
	a.schedule(Item{"key": "run"})
	if len(a.Session.State.Reminders) != 0 {
		t.Fatal("not cancelled")
	}
	a.Terminal = false
	if strings.Contains(obj.Compact(a.request().Tools), "remind_self") {
		t.Fatal("headless reminder tool")
	}
}

func TestReminderJournalBeforeCheckpoint(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	for i, args := range []Item{{"key": "run", "after_s": 60, "message": "check"}, {"key": "run"}} {
		if err := a.beginTools(false); err != nil {
			t.Fatal(err)
		}
		if err := a.tool(t.Context(), model.Call{ID: "id", Name: "remind_self", Args: args}, 1, true); err != nil {
			t.Fatal(err)
		}
		restored, err := session.Open(a.Session.Path)
		if err != nil || len(restored.State.Reminders) != 1-i {
			t.Fatal(err, restored.State.Reminders)
		}
	}
}

func TestReminderVisibleTextStillNotifies(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("started")}, []Item{say("failure detected"), reminderCall("1", "end_turn_silently", Item{})})
	defer a.Close()
	submit(t, a, "monitor")
	a.Session.State.Reminders = []session.Reminder{{Key: "job", At: time.Now(), Message: "check"}}
	if err := a.saveStatus("idle"); err != nil {
		t.Fatal(err)
	}
	if got := a.RunTurn(t.Context(), Turn{Reminders: true}); got.Status != "replied" || got.Summary != "failure detected" {
		t.Fatal(got)
	}
}

func TestEditPendingReminder(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.beginTools(false); err != nil {
		t.Fatal(err)
	}
	if err := a.tool(t.Context(), model.Call{ID: "id", Name: "remind_self", Args: Item{"key": "run", "after_s": 60, "message": "check"}}, 1, true); err != nil {
		t.Fatal(err)
	}
	selected := a.Session.State.Reminders[0]
	lock, err := a.Session.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.EditReminder(selected, 0); err == nil || len(a.Session.State.Reminders) != 1 {
		t.Fatal("edited while locked", err)
	}
	lock.Close()
	if err := a.EditReminder(selected, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := a.EditReminder(selected, 0); err == nil {
		t.Fatal("cancelled a replacement")
	}
	fresh, err := session.Open(a.Session.Path)
	if err != nil || !fresh.HasToolProgress() || len(fresh.State.Reminders) != 1 || !fresh.State.Reminders[0].At.After(selected.At) {
		t.Fatal(err, fresh.State)
	}
}
