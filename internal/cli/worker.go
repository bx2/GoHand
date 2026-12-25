package cli

import (
	"context"
	"maps"
	"strings"
	"time"
)

// Only the foreground worker owns the agent. Its lifecycle ends on the UI
// goroutine, after every earlier stream event, not when run returns.
type foreground struct {
	cancel  context.CancelFunc
	closing bool
}

func (f *foreground) busy() bool { return f.cancel != nil }

func (f *foreground) interrupt() {
	if f.busy() {
		f.closing = true
		f.cancel()
	}
}

// A completion applies results on the UI goroutine and requests what to do
// with input the worker did not consume. Only the controller drains the inbox.
type completion func() queueAction

type queueAction int

const (
	restoreDraft queueAction = iota
	sendQueued
)

func (f *foreground) start(parent context.Context, events chan<- event, run func(context.Context) completion, finish func(completion, bool)) {
	ctx, cancel := context.WithCancel(parent)
	f.cancel = cancel
	go func() {
		done := run(ctx)
		events <- event{done: func() {
			// Escape may arrive while the result is in the event queue.
			interrupted := ctx.Err() != nil
			cancel()
			*f = foreground{}
			finish(done, interrupted)
		}}
	}()
}

func (u *app) work(label string, run func(context.Context) completion) {
	if u.busy() {
		return
	}
	u.activity, u.started = label, time.Now()
	u.streamed, u.scroll = 0, 0
	u.resetStreams()
	u.foreground.start(u.ctx, u.events, run, u.finishWork)
}

func (u *app) finishWork(done completion, interrupted bool) {
	u.activity, u.running, u.output, u.tail = "", "", "", ""
	u.preview = nil
	// Settle even late edits before a queued prompt can start another turn.
	if u.pendingSettings != nil {
		u.settingsApplied(u.a.FinishSettings())
	}
	u.s, u.c, u.estimate = u.a.Session, u.a.Config, u.a.Estimate
	u.s.State.IncludeWorkers(u.a.WorkerUsage())
	action := restoreDraft
	if done != nil {
		action = done()
	}
	u.resetStreams()
	if interrupted {
		action = restoreDraft
	}
	u.settleQueue(action)
}

func (u *app) commandResult(err error) queueAction {
	if err != nil {
		u.error(err)
		return restoreDraft
	}
	return sendQueued
}

func (u *app) settleQueue(action queueAction) {
	pending := u.a.TakePending()
	queued := u.queued
	u.queued = nil
	if len(pending) == 0 {
		return
	}
	// Keep typed drafts separate from expanded prompts. An expansion can
	// begin with ! or / and would become a command on the next Enter.
	original := make(map[int]queuedMessage, len(queued))
	for _, q := range queued {
		original[q.ID] = q
	}
	var lines []string
	var drafts []editorDraft
	var messages []queuedMessage
	recalled, overBudget := false, false
	images, separate := false, u.reviewingDraft
	for _, m := range pending {
		if action == sendQueued && !u.quitting {
			m.PrepareImages(u.a.Config.ImageLimit)
		}
		if m.Restore {
			u.error(m.ImageErr)
			overBudget = overBudget || m.OverBudget
			action = restoreDraft
		}
		if m.Shell == nil {
			q := original[m.ID]
			q.QueuedInput = m
			d := u.queuedDraft(q)
			// A recalled marker can have been deleted and retyped literally.
			if q.History == u.historyAt+1 && u.editor.Text == d.text &&
				maps.Equal(u.editor.Images, d.bindings.images) && maps.Equal(u.editor.Pastes, d.bindings.pastes) {
				recalled = true
			}
			separate = separate || m.Restore || q.Recovered || strings.HasPrefix(q.Draft, "/")
			lines = append(lines, m.Text)
			if d.text == "" {
				d.text = m.Text
			}
			drafts = append(drafts, d)
			messages = append(messages, q)
			images = images || len(m.Images) > 0
			continue
		}
		// If the previous turn ended before its next model step, keep the
		// result for the next prompt. Never let a failed save send the prompt.
		if err := u.a.ShareShell(*m.Shell); err != nil {
			u.error(err)
			action = restoreDraft
		} else {
			u.say(shellShared)
		}
		u.s = u.a.Session
	}
	// Shared shell results survive shutdown; never send a prompt on exit.
	if u.quitting {
		return
	}
	if overBudget {
		u.say("Queued input won't fit the new window. Run /compact or choose a larger window before sending.")
	}
	if len(lines) == 0 {
		return
	}
	if action != sendQueued {
		// History navigation parks the unfinished draft outside the editor.
		// Don't duplicate a recalled prompt or lose the parked text on reset.
		browsing := u.historyAt < len(u.history)
		if u.editor.Text != "" && !recalled {
			drafts = append(drafts, u.currentDraft())
		}
		if browsing && u.savedDraft.text != "" {
			drafts = append(drafts, u.savedDraft)
			separate = true
		}
		// One Enter confirms one rejected prompt. In particular, never turn
		// the next prompt or unfinished input into arguments to a slash command.
		u.menu = nil
		u.historyAt, u.savedDraft = len(u.history), editorDraft{}
		// Keep the usual combined interrupted draft only when its markers
		// are unambiguous. Never bind a literal in another prompt.
		for _, d := range drafts {
			for _, key := range draftMarker.FindAllString(d.text, -1) {
				if d.bindings.images[key] == "" && d.bindings.pastes[key] == "" {
					separate = true
				}
			}
		}
		separate = separate || strings.HasPrefix(u.editor.Text, "/")
		u.setDraft(drafts[0])
		if separate {
			u.reviewingDraft = true
			u.recovered = append(drafts[1:], u.recovered...)
		} else if len(drafts) > 1 {
			parts := []string{drafts[0].text}
			for _, d := range drafts[1:] {
				parts = append(parts, d.text)
				maps.Copy(u.editor.Images, d.bindings.images)
				maps.Copy(u.editor.Pastes, d.bindings.pastes)
			}
			u.editor.Set(strings.Join(parts, "\n\n"))
		}
		return
	}
	turn := cliTurn(u.c, messages[0].Message)
	if initial := messages[0].InitialContext; initial != nil {
		turn.InitialContext = initial
	}
	if images {
		// Keep each caption and its captured bytes together. Queue the rest
		// before starting the worker so the first call includes every message.
		for _, q := range messages[1:] {
			q.QueuedInput = u.a.Queue(q.Message)
			q.Recovered = separate
			u.queued = append(u.queued, q)
		}
		u.addUser(Item{"text": messages[0].Text, "attachments": messages[0].Images})
	} else {
		turn.Text = strings.Join(lines, "\n\n")
		if len(lines) > 1 && imageMarker.MatchString(turn.Text) {
			turn.ImageMarkers = []Item{} // All markers in these text-only messages are literal.
		}
		u.push("user", turn.Text)
	}
	u.startPreparedTurn(turn)
}
