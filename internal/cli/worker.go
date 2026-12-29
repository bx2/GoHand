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
	for len(u.turns) > 0 && !u.turnsPaused && !u.busy() && !u.quitting {
		q := u.turns[0]
		u.turns = slices.Delete(u.turns, 0, 1)
		if preparingImages(q.Images) || u.finalizeQueuedImages(&q) {
			u.sendMessage(q.Draft, q.Message)
			return
		}
	}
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
	var messages []agent.Message
	images := false
	for _, m := range pending {
		if m.Shell == nil {
			lines = append(lines, m.Text)
			messages = append(messages, m.Message)
			images = images || len(m.Images) > 0
			continue
		}
		// If the previous turn ended before its next model step, keep the
		// result for the next prompt. Never let a failed save send the prompt.
		share(*m.Shell)
	}
	if len(lines) == 0 {
		return
	}
	text := strings.Join(lines, "\n\n")
	if action != sendQueued {
		// Never turn a private command into part of a recovered prompt.
		if commandDraft(u.editor.Text) {
			for _, m := range messages {
				u.keepLiveDraft(m.Images)
			}
			u.show("Kept command in input · ↑ or ctrl+r recalls interrupted prompts")
			return
		}
		if u.editor.Text != "" {
			text += "\n\n" + u.editor.Text
		}
		u.editor.Set(literalDraft(text))
		return
	}
	if images {
		// Keep each caption and its captured bytes together. Queue the rest
		// before starting the worker so the first call includes every message.
		for _, m := range messages[1:] {
			u.queue(literalDraft(m.Text), m)
		}
		u.addUser(Item{"text": messages[0].Text, "attachments": messages[0].Images})
		u.startTurn(messages[0])
		return
	}
	u.push("user", text)
	u.startTurn(agent.Message{Text: text})
}
