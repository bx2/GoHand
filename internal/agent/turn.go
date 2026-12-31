package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
)

// Turn describes a single submission.
type Turn struct {
	Message
	InitialContext func() (string, error) // evaluated only for the first prompt, including after rewind
	ResumeContext  string                 // optional, e.g. an editor's refreshed server list
	incoming       *transfer
	Reminders      bool // automatic terminal follow-up, not a person’s prompt
	mailOnly       bool // a direct message reactivated a worker
	HeadlessTask   bool // only a new -p task ends in "done" rather than "replied"
}

func (m *Message) stamp() {
	if m.SubmittedAt.IsZero() {
		m.SubmittedAt = time.Now()
	}
}

// ModelText keeps generated metadata out of drafts and prompt history.
func (m Message) ModelText() string {
	if m.SubmittedAt.IsZero() {
		return m.Text
	}
	return "[sent " + m.SubmittedAt.Format(time.RFC3339) + "]\n" + m.Text
}

// Submit a plain prompt without adding environment instructions.
func (a *Agent) Submit(ctx context.Context, m Message, headlessTask bool) Outcome {
	return a.RunTurn(ctx, Turn{Message: m, HeadlessTask: headlessTask})
}

// RunTurn refreshes before deciding which context to send.
func (a *Agent) RunTurn(ctx context.Context, turn Turn) Outcome {
	if a.self == nil && !turn.Reminders {
		turn.stamp()
	}
	var result Outcome
	err := a.withWriter(func() error {
		result = a.submit(ctx, turn)
		return nil
	})
	if turn.Reminders && errors.Is(err, files.ErrBusy) {
		return Outcome{Status: "deferred"}
	}
	if err != nil {
		return failed(err)
	}
	return result
}

// The model sees the complete input. History and the rewind
// picker use only the person's message, not generated instructions.
type prompt struct {
	Message
	input, checkpoint string
	queueID           int
}

func (a *Agent) add(p prompt) {
	p.Images = model.SnapshotParts(a.Session.Path, p.Images)
	parts := append([]Item{model.Input(p.input)}, p.Images...)
	a.appendUser(parts)
	a.recordPrompt(p, false)
}

func (a *Agent) recordPrompt(p prompt, steered bool) {
	a.checking = false
	d := Item{"text": p.Text, "images": len(p.Images), "queued": p.queueID != 0}
	if steered {
		d["steered"] = true
	}
	if len(p.Images) > 0 {
		d["attachments"] = p.Images
	}
	if p.checkpoint != "" {
		d["checkpoint"] = p.checkpoint
	}
	a.record("user", d)
	if p.queueID != 0 {
		a.notify("delivered", d.With(Item{"queue_id": p.queueID}))
	} else if a.Terminal && len(p.Images) > 0 {
		// The terminal already displayed this prompt before the worker started.
		a.notify("prompt_attachments", d.Pick("attachments"))
	}
	a.Session.Asked = time.Now()
}

func (a *Agent) beginTurn(t Turn) error {
	p := prompt{Message: t.Message, input: t.ModelText()}
	first := a.First()
	var initial string
	var err error
	if first && t.InitialContext != nil {
		initial, err = t.InitialContext()
		if err != nil {
			return err
		}
	}
	if a.Terminal && !t.mailOnly && !t.Reminders {
		p.checkpoint, err = a.checkpoint()
		if err != nil {
			return err
		}
	}
	if !first {
		p.input = t.ResumeContext + p.input
	} else if t.InitialContext != nil {
		p.input = initial + p.input
		p.Text = strings.TrimSuffix(t.Text, "\n")
	}
	// Parent mail accumulated between turns predates the new prompt. A
	// worker, however, can receive mail as soon as its ID is published:
	// let the loop deliver it after the initial assignment, never before.
	if a.self == nil {
		a.deliverMail()
	}
	if t.Reminders {
		a.beginChecks(time.Now())
	} else if !t.mailOnly {
		a.add(p)
		a.received(t.incoming, "first")
	}
	a.Session.State.Fresh = false
	return a.save("running")
}

func (a *Agent) submit(ctx context.Context, turn Turn) Outcome {
	if turn.Reminders {
		if !a.Terminal || a.self != nil || !a.Session.State.Due(time.Now()) {
			return Outcome{Status: "silent"}
		}
		a.checking = true
		defer func() { a.checking = false; a.silentEnd = false }()
	}
	if err := a.Config.Check(); err != nil {
		return failed(err)
	}
	// A worker can be stopped before this goroutine gets scheduled. Save
	// its initial task and environment even then, so a later message can
	// resume it. The loop checks cancellation before calling the model.
	if ctx.Err() != nil && (a.self == nil || turn.mailOnly) {
		return a.interruptTurn()
	}
	a.reload("between turns")
	a.repair()
	a.flush()
	a.Session.State.Deadline = 0
	a.partial.Reset()
	if a.self == nil {
		if turn.InitialContext != nil {
			turn.InitialContext = sync.OnceValues(turn.InitialContext)
		}
		a.initial = turn.InitialContext
		if err := a.prepareStandbys(ctx); err != nil {
			return failed(err)
		}
		a.team.setActive(true)
		defer a.team.setActive(false)
	}
	if err := a.beginTurn(turn); err != nil {
		return failed(err)
	}
	result := a.loop(ctx, turn.HeadlessTask)
	if a.team.lines {
		a.clearView()
	}
	if ctx.Err() != nil {
		result = a.interruptTurn()
		a.items, _ = model.Pair(a.Config.Provider, a.items, "[interrupted by the user before this finished]")
		if cut := strings.TrimSpace(a.partial.String()); cut != "" {
			a.record("assistant", Item{"text": cut, "partial": true})
			a.items = append(a.items, model.Assistant(a.Config.Provider, cut))
		}
		a.notes = append(a.notes, "[harness] the user interrupted your previous turn.")
		a.record("interrupt", nil)
	} else {
		a.syncWorkers()
	}
	status := result.Status
	if !turn.HeadlessTask && (result.OK() || status == "interrupted") {
		status = "idle"
	}
	// The loop returns success immediately after persisting the response.
	// Only the status changes here. Errors and interruption may still have
	// unsaved edits, partial output or newly paired tool results.
	save := a.save
	if result.OK() {
		save = a.saveStatus
	}
	if err := save(status); err != nil {
		return failed(err)
	}
	a.record("finish", Item{"status": status, "outcome": result.Status, "summary": result.Summary, "state": a.Session.State})
	if a.issue != nil {
		return failed(a.issue)
	}
	if result.Status == "silent" {
		a.notify("finish", Item{"outcome": result.Status})
	}
	return result
}

// A root interrupt also joins work left running by earlier turns. Stopping
// an individual worker must leave the rest of the team alone.
func (a *Agent) interruptTurn() Outcome {
	if a.self == nil {
		a.team.stopAll(false)
		a.syncWorkers()
	}
	return Outcome{"interrupted", "interrupted by the user"}
}
