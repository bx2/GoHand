package cli

import (
	"context"
	"slices"
	"testing"
	"time"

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
