package agent

import (
	"context"
	"strings"
	"time"

	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/snapshot"
)

// Turn describes a single submission. Generated context and file capture are
// never properties of a queued Message or mutable hooks on the active Agent.
type Turn struct {
	Message
	InitialContext func() (string, error) // evaluated only for the first prompt, including after rewind
	ResumeContext  string                 // optional, e.g. an editor's refreshed server list
	CaptureFiles   bool
	HeadlessTask   bool // only a new -p task ends in "done" rather than "replied"
}

// Submit a plain prompt without adding environment instructions or file snapshots.
func (a *Agent) Submit(ctx context.Context, m Message, headlessTask bool) Outcome {
	return a.RunTurn(ctx, Turn{Message: m, HeadlessTask: headlessTask})
}

// RunTurn refreshes before deciding which context to send. The lock covers
// cancellation cleanup and both captures, including the final history entry.
func (a *Agent) RunTurn(ctx context.Context, turn Turn) Outcome {
	var result Outcome
	err := a.withWriter(func() error {
		result = a.submit(ctx, turn)
		return nil
	})
	if err != nil {
		return failed(err)
	}
	return result
}

// The model sees the complete input. History, file labels and the rewind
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
	}
	a.Session.Asked = time.Now()
}

func (a *Agent) beginTurn(t Turn) error {
	p := prompt{Message: t.Message, input: t.Text}
	first := a.First()
	var initial string
	var err error
	if first && t.InitialContext != nil {
		initial, err = t.InitialContext()
		if err != nil {
			return err
		}
	}
	if a.Terminal {
		p.checkpoint, err = a.checkpoint()
		if err != nil {
			return err
		}
	}
	if !first {
		p.input = t.ResumeContext + t.Text
	} else if t.InitialContext != nil {
		// Always rebuild under the lock. A separate user-role message keeps
		// the cacheable prefix identical when the project hasn't changed.
		if a.Client.UseCachePrefix() && a.Session.Empty() && len(a.items) == 0 {
			a.appendUser([]Item{model.Input(initial)})
		} else {
			p.input = initial + t.Text
		}
		p.Text = strings.TrimSuffix(t.Text, "\n")
	}
	a.add(p)
	a.Session.State.Fresh = false
	return a.save("running")
}

// A normal final capture gets the same budget as the initial capture. If
// interrupted before or during capture, a tool may already have changed
// files. Give it one bounded cleanup attempt under the writer lock.
func captureAfterTurn(ctx context.Context, capture func(context.Context) (string, error)) (string, error) {
	if ctx.Err() == nil {
		if id, err := capture(ctx); err == nil || ctx.Err() == nil {
			return id, err
		}
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return capture(cleanup)
}

// File checkpoints are best effort: the model can still work without Git.
func (a *Agent) captureFiles(ctx context.Context, label string) func() {
	store := snapshot.New(a.Session.Dir)
	before, err := store.CaptureContext(ctx)
	if err != nil {
		a.notify("snapshot_failed", Item{"error": err.Error()})
		return nil
	}
	return func() {
		after, err := captureAfterTurn(ctx, store.CaptureContext)
		if err == nil {
			err = a.Session.Append("snapshot", Item{"before": before, "after": after, "label": obj.Clip(label, 4000)})
		}
		if err != nil {
			a.notify("snapshot_failed", Item{"error": err.Error()})
		}
	}
}

func (a *Agent) submit(ctx context.Context, turn Turn) Outcome {
	if err := a.Config.Check(); err != nil {
		return failed(err)
	}
	if ctx.Err() != nil {
		return Outcome{"interrupted", "interrupted by the user"}
	}
	a.reload("between turns")
	a.repair()
	a.flush()
	a.Session.State.Deadline = 0
	a.partial.Reset()
	if err := a.beginTurn(turn); err != nil {
		return failed(err)
	}
	if turn.CaptureFiles {
		if finish := a.captureFiles(ctx, turn.Text); finish != nil {
			defer finish()
		}
	}
	result := a.loop(ctx, turn.HeadlessTask)
	if ctx.Err() != nil {
		a.items, _ = model.Pair(a.Config.Provider, a.items, "[interrupted by the user before this finished]")
		if cut := strings.TrimSpace(a.partial.String()); cut != "" {
			a.record("assistant", Item{"text": cut, "partial": true})
			a.items = append(a.items, model.Assistant(a.Config.Provider, cut))
		}
		a.notes = append(a.notes, "[harness] the user interrupted your previous turn.")
		a.record("interrupt", nil)
		result = Outcome{"interrupted", "interrupted by the user"}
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
	return result
}
