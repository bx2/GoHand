package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/agent"
	"gohand/internal/model"
	"gohand/internal/termui"
)

func TestInterruptBeforeWorkerCompletion(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.userShell("!!printf done")
	u.submit("do not send")
	u.editor.Set("draft")
	// Let the command exit but hold its completion until Escape reaches the UI.
	select {
	case ev := <-u.events:
		u.key(termui.Esc)
		if !u.closing {
			t.Fatal("terminal didn't register the interrupt")
		}
		ev.done()
	case <-time.After(5 * time.Second):
		t.Fatal("no shell completion")
	}
	if u.busy() {
		u.cancel()
		select {
		case ev := <-u.events:
			if ev.done != nil {
				ev.done()
			}
		case <-time.After(5 * time.Second):
			t.Fatal("could not stop unintended next turn")
		}
		t.Fatal("started a new turn after interrupt")
	}
	if u.closing || len(u.queued) != 0 || len(u.a.TakePending()) != 0 || u.editor.Text != "do not send\n\ndraft" {
		t.Fatalf("didn't restore the interrupted input: %q", u.editor.Text)
	}
}

func TestBackgroundShellDoesNotFinishForegroundWork(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.work("Reading models", func(ctx context.Context) completion {
		<-ctx.Done()
		return nil
	})
	defer u.interrupt()
	u.submit("one")
	u.submit("two")
	u.editor.Set("draft")
	u.userShell("!!printf private")
	wait := func() {
		t.Helper()
		select {
		case ev := <-u.events:
			ev.done()
		case <-time.After(5 * time.Second):
			t.Fatal("missing completion")
		}
	}
	wait()
	if !u.busy() || len(u.queued) != 2 || u.editor.Text != "draft" {
		t.Fatal("background result settled foreground input", u.queued, u.editor.Text)
	}
	u.key(termui.Esc)
	wait()
	if u.busy() || len(u.queued) != 0 || u.editor.Text != "one\n\ntwo\n\ndraft" {
		t.Fatal("wrong order or duplicate completion", u.queued, u.editor.Text)
	}
}

func TestQueueSeparateTurns(t *testing.T) {
	u, requests := uploadSession(t)
	u.work("Busy", func(context.Context) completion { return func() queueAction { return sendQueued } })
	finish := nextUploadEvent(t, u).done
	u.handleKeys([]string{termui.Paste + "first", termui.AltEnter, termui.Paste + "second", termui.AltEnter, termui.Paste + "steer", termui.Enter})
	if len(u.queued) != 1 || u.queued[0].Text != "steer" || len(u.turns) != 2 {
		t.Fatal(u.queued, u.turns)
	}
	finish()
	finishImageTurn(t, u)
	if len(requests) != 3 || !slices.Equal(u.s.Prompts(), []string{"steer", "first", "second"}) {
		t.Fatal(len(requests), u.s.Prompts())
	}
}

func TestPauseQueuedTurns(t *testing.T) {
	u, requests := uploadSession(t)
	u.work("Busy", func(context.Context) completion { return func() queueAction { return sendQueued } })
	finish := nextUploadEvent(t, u).done
	u.handleKeys([]string{termui.Paste + "first", termui.AltEnter})
	u.addImage(shotA)
	u.key(termui.AltEnter)
	u.key(termui.Esc)
	finish()
	if u.busy() || !u.turnsPaused || len(u.turns) != 2 || u.editor.Text != "" {
		t.Fatal("didn't pause", u.turns)
	}
	u.key(termui.Up)
	if u.editor.Text != "[Image #1] " || len(u.images) != 1 {
		t.Fatal(u.editor.Text, u.images)
	}
	u.key("\x03")
	u.key(termui.AltEnter)
	finishImageTurn(t, u)
	if len(requests) != 1 || !slices.Equal(u.s.Prompts(), []string{"first"}) {
		t.Fatal(u.s.Prompts())
	}
}

func TestClearedPasteStaysOutOfWithdrawnPrompt(t *testing.T) {
	u, requests := uploadSession(t)
	u.work("Busy", func(context.Context) completion { return func() queueAction { return sendQueued } })
	finish := nextUploadEvent(t, u).done
	const literal = "Explain [Pasted text #1 +21 lines]"
	u.handleKeys([]string{termui.Paste + literal, termui.AltEnter})
	u.key(termui.Paste + strings.Repeat("discarded\n", 20))
	u.key("\x03")
	if u.editor.Text != "" || len(u.turns) != 1 {
		t.Fatal("expected an empty editor and one queued draft")
	}
	u.key(termui.Up)
	if u.editor.Text != literal || len(u.turns) != 0 {
		t.Fatalf("did not withdraw queued draft: %q", u.editor.Text)
	}
	u.key(termui.Enter)
	finish()
	finishImageTurn(t, u)
	if len(requests) != 1 {
		t.Fatalf("got %d requests, want one", len(requests))
	}
	items := (<-requests).Objects("input")
	if got := model.Text(items[len(items)-1]["content"]); !strings.HasSuffix(got, literal) {
		t.Fatalf("withdrew %q but sent %q", literal, got)
	}
}

func TestClearDraftWhileBusy(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
	defer u.interrupt()
	u.handleKeys([]string{termui.Paste + "later", termui.AltEnter, termui.Paste + "now", termui.Enter})
	u.addImage(shotA)
	u.key("\x03")
	if u.quitting || u.closing || !u.busy() || len(u.turns) != 1 || len(u.queued) != 1 || u.editor.Text != "" || len(u.images) != 0 {
		t.Fatal("clear affected work or left draft content")
	}
	u.key("\x03")
	if !u.quitting || !u.closing {
		t.Fatal("did not quit")
	}
	nextUploadEvent(t, u).done()
}

func TestPausedQueueAllowsReminders(t *testing.T) {
	u := reminderApp(t, "http://127.0.0.1:1")
	u.turns = []queuedMessage{{Draft: "later"}}
	u.turnsPaused = true
	u.screen.Width = 90
	hint := func() bool { return strings.Contains(strings.Join(u.progress(time.Now()), " "), "alt+enter resumes") }
	if !hint() {
		t.Fatal("missing resume shortcut")
	}
	u.editor.Set("draft")
	if hint() || !u.startReminders() {
		t.Fatal("draft hid reminder or advertised resume")
	}
	u.editor.Set("")
	if hint() {
		t.Fatal("cannot resume during reminder")
	}
	finishImageTurn(t, u)
	if !u.turnsPaused || len(u.turns) != 1 {
		t.Fatal("reminder disturbed paused queue")
	}
}

func TestFutureTurnUploads(t *testing.T) {
	for _, broken := range []bool{false, true} {
		u := sessionApp(t, "http://127.0.0.1:1")
		u.cancel = func() {}
		data := previewPNG(t, 2304, 30)
		count := maxAttachments + 1
		if broken {
			data = data[:33]
			count = 1
		}
		for range count {
			u.addImage(data)
		}
		u.key(termui.AltEnter)
		u.cancel = nil
		u.turnsPaused = true
		for range count {
			nextUploadEvent(t, u).done()
		}
		if broken {
			if len(u.turns) != 0 || u.turnsPaused {
				t.Fatal("failed image left a paused turn")
			}
		} else if len(u.turns) != 1 || len(u.turns[0].Images) != maxAttachments || !strings.Contains(u.flash, "Only 8 images") {
			t.Fatal("missing attachment limit", u.flash)
		}
	}
}

func TestPendingTextKeepsSubmissionTimes(t *testing.T) {
	u, requests := uploadSession(t)
	sent := time.Date(2026, 12, 29, 1, 2, 3, 0, time.UTC)
	u.queue("one", agent.Message{Text: "one", SubmittedAt: sent})
	u.queue("two", agent.Message{Text: "two", SubmittedAt: sent.Add(time.Minute)})
	u.settleQueue(sendQueued)
	finishImageTurn(t, u)
	if len(requests) != 1 || !slices.Equal(u.s.Prompts(), []string{"one", "two"}) {
		t.Fatal(len(requests), u.s.Prompts())
	}
	items := (<-requests).Objects("input")
	if len(items) < 2 || !strings.HasSuffix(model.Text(items[len(items)-2]["content"]), "[sent 2026-12-29T01:02:03Z]\none") || model.Text(items[len(items)-1]["content"]) != "[sent 2026-12-29T01:03:03Z]\ntwo" {
		t.Fatal("lost original submission times")
	}
}
