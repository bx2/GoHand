package agent

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gohand/internal/model"
	"gohand/internal/session"
)

var reminderTools = []Item{
	{"type": "function", "name": "remind_self", "strict": false, "description": "Proactively schedule a one-time follow-up on unfinished work before ending your turn. Use a short task key; the same key replaces a pending check. Omit both after_s and message to cancel that key. Runs when this terminal session is idle or resumed, not while closed.", "parameters": Item{"type": "object", "properties": Item{"key": Item{"type": "string"}, "after_s": Item{"type": "integer", "minimum": 1, "maximum": 86400}, "message": Item{"type": "string"}}, "required": []string{"key"}, "additionalProperties": false}},
	{"type": "function", "name": "end_turn_silently", "description": "Only on an automatic reminder check with nothing meaningful to report. Schedule another check first if work is unfinished. Call this last, without text.", "parameters": Item{"type": "object", "properties": Item{}, "additionalProperties": false}},
}

func (a *Agent) schedule(args Item) string {
	key := strings.TrimSpace(args.String("key"))
	if key == "" || len(args.Without("key", "after_s", "message")) != 0 {
		return "remind_self: expected key and optional after_s and message"
	}
	m := &a.Session.State
	same := func(r session.Reminder) bool { return r.Key == key }
	if len(args) == 1 {
		m.Reminders = slices.DeleteFunc(slices.Clone(m.Reminders), same)
		return "No pending check for " + key
	}
	seconds := args.Int("after_s")
	message := strings.TrimSpace(args.String("message"))
	if seconds < 1 || seconds > 86400 || float64(seconds) != args.Number("after_s") || message == "" {
		return "remind_self: expected a message and integer after_s from 1 to 86400"
	}
	at := time.Now().Add(time.Duration(seconds) * time.Second)
	m.Reminders = append(slices.DeleteFunc(slices.Clone(m.Reminders), same), session.Reminder{Key: key, At: at, Message: message})
	return fmt.Sprintf("Scheduled %s for %s", key, at.Format(time.RFC3339))
}

// Claim all due checks under the session writer lock. Keep model-authored
// reminder text out of developer instructions and the person's prompt history.
func (a *Agent) beginChecks(now time.Time) {
	m := &a.Session.State
	a.event("reminder_start", nil)
	var pending []session.Reminder
	for _, r := range m.Reminders {
		if r.At.After(now) {
			pending = append(pending, r)
			continue
		}
		a.appendUser([]Item{model.Input(fmt.Sprintf("[self-reminder %q] %s", r.Key, r.Message))})
	}
	m.Reminders = pending
	a.notify("reminders", Item{"pending": pending})
	a.note("[harness] Automatic follow-up. Unless a person sends a new message, skip progress updates, including before tools. Check current status and respect later instructions. Report only meaningful developments. If unchanged, reschedule unfinished work with remind_self at an appropriate interval, then call end_turn_silently without text.")
}

// EditReminder changes a pending check selected in the terminal. A zero delay
// cancels it. Never overwrite a replacement scheduled under the same key.
func (a *Agent) EditReminder(selected session.Reminder, delay time.Duration) error {
	if delay < 0 || delay > 24*time.Hour || delay%time.Second != 0 {
		return fmt.Errorf("use a whole number of seconds between 1s and 24h")
	}
	return a.withWriter(func() error {
		pending := slices.Clone(a.Session.State.Reminders)
		i := slices.IndexFunc(pending, func(r session.Reminder) bool {
			return r.Key == selected.Key && r.Message == selected.Message && r.At.Equal(selected.At)
		})
		if i < 0 {
			return fmt.Errorf("reminder changed or already ran; reopen /reminders")
		}
		if delay == 0 {
			pending = slices.Delete(pending, i, i+1)
		} else {
			pending[i].At = time.Now().Add(delay)
		}
		// A checkpoint would also close an interrupted tool batch.
		if err := a.Session.Append("reminders", Item{"state": session.State{Reminders: pending}}); err != nil {
			return err
		}
		a.Session.State.Reminders = pending
		return nil
	})
}
