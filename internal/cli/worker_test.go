package cli

import (
	"context"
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
