package cli

import (
	"slices"
	"strings"
	"time"

	"gohand/internal/session"
)

func (u *app) pickReminder() {
	// Other terminals can edit the schedule between turns. During a turn
	// the worker owns the agent and publishes changes to the UI instead.
	if !u.busy() {
		fresh, err := session.Open(u.s.Path)
		if err != nil {
			u.error(err)
			return
		}
		u.a.Session.State.Reminders = fresh.State.Reminders
		u.observe("reminders", Item{"pending": fresh.State.Reminders})
	}
	pending := slices.Clone(u.s.State.Reminders)
	if len(pending) == 0 {
		u.say("No pending reminders in this session.")
		return
	}
	slices.SortStableFunc(pending, func(a, b session.Reminder) int { return a.At.Compare(b.At) })
	var rows []choice
	for _, r := range pending {
		rows = append(rows, choice{Label: r.At.Local().Format("Jan 2 15:04:05") + " · " + strings.Join(strings.Fields(text(r.Key)), " "), Hint: strings.Join(strings.Fields(text(r.Message)), " ")})
	}
	u.choose("Scheduled reminders", "Local time · select a reminder to view it", rows, 0, func(i int, _ string) {
		if i < 0 {
			return
		}
		r := pending[i]
		actions := []choice{{Label: "Back"}}
		details := text(r.Message)
		if u.busy() {
			details = "Edits are available when the turn ends.\n" + details
		} else {
			actions = append(actions, choice{Label: "Reschedule"}, choice{Label: "Cancel reminder"})
		}
		u.choose(rows[i].Label, details, actions, 0, func(action int, _ string) {
			switch action {
			case 0:
				u.pickReminder()
			case 1:
				u.askReminderDelay(r, "")
			case 2:
				u.choose("Cancel reminder?", rows[i].Label, []choice{{Label: "Keep reminder"}, {Label: "Cancel reminder"}}, 0, func(confirm int, _ string) {
					if confirm == 1 {
						u.editReminder(r, 0)
					}
				})
			}
		})
		u.panel.ScrollSubtitle = true
	})
}

func (u *app) askReminderDelay(r session.Reminder, initial string) {
	u.ask("Reschedule from now", "Use 1s to 24h in whole seconds, e.g. 15m or 1h30m.", initial, false, func(value string) {
		delay, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || delay < time.Second || delay > 24*time.Hour || delay%time.Second != 0 {
			u.askReminderDelay(r, value)
			u.panel.Title = "Invalid delay · reschedule from now"
			return
		}
		u.editReminder(r, delay)
	})
}

func (u *app) editReminder(r session.Reminder, delay time.Duration) {
	if u.busy() {
		u.show("Wait for the current turn to finish, then reopen /reminders.")
		return
	}
	err := u.a.EditReminder(r, delay)
	u.observe("reminders", Item{"pending": u.a.Session.State.Reminders})
	if err != nil {
		u.error(err)
		return
	}
	if !u.s.State.Due(time.Now()) {
		u.remindersPaused = false
	}
	if delay == 0 {
		u.show("Reminder cancelled")
	} else {
		u.show("Reminder rescheduled in " + delay.String())
	}
}
