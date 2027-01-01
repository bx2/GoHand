package cli

import (
	"context"
	"slices"
	"strings"
	"time"

	"gohand/internal/agent"
)

// Only the foreground worker owns the agent. Its lifecycle ends on the UI
// goroutine, after every earlier stream event, not when run returns.
type foreground struct {
	cancel      context.CancelFunc
	closing     bool
	toolPos     int // one-based position of the active tool call
	imagePrompt int // one-based log position awaiting snapshot references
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
	u.checking = false
	u.activity, u.running, u.output, u.tail = "", "", "", ""
	u.preview = nil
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
	if u.pendingPlanWindow {
		u.applyPlanWindow()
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

// Expanded paste or prompt text must not become executable when restored.
func literalDraft(text string) string {
	if strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/") {
		return " " + text
	}
	return text
}

func (u *app) pendingMessages(yield func(queuedMessage) bool) {
	for _, queue := range [][]queuedMessage{u.queued, u.turns} {
		for _, q := range queue {
			if !yield(q) {
				return
			}
		}
	}
}

func (u *app) nextTurn() {
	if len(u.turns) == 0 || u.turnsPaused || u.busy() || u.quitting {
		return
	}
	q := u.turns[0]
	u.turns = slices.Delete(u.turns, 0, 1)
	u.sendMessage(q.Draft, q.Message)
}

func (u *app) settleQueue(action queueAction) {
	// Undelivered steering gets the first chance to start a follow-up.
	defer func() {
		if action == restoreDraft {
			u.turnsPaused = len(u.turns) > 0
			return
		}
		u.nextTurn()
	}()
	if action == sendQueued && u.staged() && !u.initialReady() {
		u.waitForImages()
		return
	}
	firstReady := u.initialReady()
	u.starting = false
	share := func(result agent.ShellOutput) {
		if err := u.a.ShareShell(result); err != nil {
			u.error(err)
			action = restoreDraft
		}
		u.s = u.a.Session
	}
	if !u.quitting {
		for _, result := range u.leadingShell {
			share(result)
		}
	}
	u.leadingShell = nil
	// An idle submission starts a turn of its own. Leave later prompts and
	// shared shell output in the inbox in their original interleaving.
	if action == sendQueued && firstReady {
		first := u.queued[0]
		if u.a.Unqueue(first.ID) {
			u.queued = slices.Delete(u.queued, 0, 1)
			u.addUser(Item{"text": strings.TrimSpace(first.Draft), "attachments": first.Images})
			u.startTurn(first.Message)
			return
		}
	}
	pending := u.a.TakePending()
	queued := u.queued
	u.discardPaths(queued)
	u.queued = nil
	// Interrupted before preparation: these never reached the inbox.
	for _, q := range queued {
		if q.ID == 0 {
			if u.finalizeQueuedImages(&q) {
				pending = append(pending, q.QueuedInput)
			}
			for _, result := range q.following {
				pending = append(pending, agent.QueuedInput{Shell: &result})
			}
		}
	}
	if len(pending) == 0 || u.quitting {
		return
	}
	var lines []string
	for i, m := range pending {
		if m.Shell != nil {
			// Save leading results even without a prompt. A failed save
			// switches to draft recovery instead of sending the prompt.
			share(*m.Shell)
		} else if action == sendQueued {
			u.startFollowUp(m.Message, pending[i+1:])
			return
		} else {
			lines = append(lines, m.Text)
		}
	}
	if len(lines) == 0 {
		return
	}
	// Never turn a private command into part of a recovered prompt.
	if commandDraft(u.editor.Text) {
		for _, m := range pending {
			u.keepLiveDraft(m.Images)
		}
		u.show("Kept command in input · ↑ or ctrl+r recalls interrupted prompts")
		return
	}
	text := strings.Join(lines, "\n\n")
	if u.editor.Text != "" {
		text += "\n\n" + u.editor.Text
	}
	u.editor.Set(literalDraft(text))
}

// The first prompt starts the turn. Keep later submissions and shared
// results interleaved in the inbox for the first model step.
func (u *app) startFollowUp(first agent.Message, rest []agent.QueuedInput) {
	for _, m := range rest {
		if m.Shell != nil {
			u.queueShell(*m.Shell)
		} else {
			u.queue(literalDraft(m.Text), m.Message)
		}
	}
	u.addUser(Item{"text": first.Text, "attachments": first.Images})
	u.startTurn(first)
}
