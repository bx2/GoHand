package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func TestDelayedShellStaysInOriginSession(t *testing.T) {
	for _, tc := range []struct {
		name, prefix string
		busy         bool
	}{
		{"idle", "!", false}, {"busy", "!", true}, {"private", "!!", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			u := screenApp(t)
			u.ctx, u.events = t.Context(), make(chan event, 1)
			u.opts = options{dir: t.TempDir()}
			c, err := config.New(u.opts.dir, true, nil, Item{"auth": "none", "api_base": "http://127.0.0.1:1"})
			if err != nil {
				t.Fatal(err)
			}
			open := func() {
				t.Helper()
				a, err := u.opts.start(session.Session{}, c)
				if err != nil {
					t.Fatal(err)
				}
				u.a, u.s, u.c, u.log = a, a.Session, c, nil
			}
			open()
			origin := u.s
			u.cancel = func() {}
			u.userShell(tc.prefix + "printf 'output-%s' 'A'")
			// Hold completion in the event queue until the next session is active.
			u.cancel = nil
			open()
			if tc.busy {
				u.cancel = func() {}
			}
			select {
			case ev := <-u.events:
				ev.done()
			case <-time.After(5 * time.Second):
				t.Fatal("shell completion timed out")
			}
			if len(u.log) != 0 || u.flash != "" || len(u.a.TakePending()) != 0 || strings.Contains(files.Text(u.s.File(session.HistoryFile)), "output-A") || strings.Contains(files.Text(u.s.File("transcript.json")), "output-A") {
				t.Fatal("shell result leaked to the new session")
			}
			shared := tc.prefix == "!"
			if strings.Contains(files.Text(origin.File("transcript.json")), "output-A") != shared {
				t.Fatal("wrong sharing in original transcript")
			}
			shells := 0
			for _, e := range origin.Visible() {
				if e.String("type") == "shell" && e.String("output") == "output-A" {
					shells++
				}
			}
			if shared && shells != 1 || !shared && shells != 0 {
				t.Fatalf("unexpected shell history: %d entries", shells)
			}
		})
	}
}

func TestForegroundWorkSettlesQueuedInput(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		send          bool
	}{
		{"private", "!!printf private", true},
		{"cancelled", "!!sleep 30", false},
		{"picker", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			u := screenApp(t)
			u.ctx, u.events = t.Context(), make(chan event, 32)
			u.opts = options{dir: t.TempDir()}
			c, err := config.New(u.opts.dir, true, nil, Item{"auth": "none", "api_base": "http://127.0.0.1:1"})
			if err != nil {
				t.Fatal(err)
			}
			a, err := u.opts.start(session.Session{}, c)
			if err != nil {
				t.Fatal(err)
			}
			u.a, u.s, u.c = a, a.Session, c
			if tc.command == "" {
				u.work("Reading models", func(context.Context) completion {
					return func() queueAction { u.choose("Model", "", nil, 0, nil); return restoreDraft }
				})
			} else {
				u.userShell(tc.command)
			}
			u.submit("queued prompt")
			u.editor.Set("new draft")
			if tc.name == "cancelled" {
				u.cancel()
			}
			wait := func() {
				t.Helper()
				select {
				case e := <-u.events:
					e.done()
				case <-time.After(5 * time.Second):
					t.Fatal("worker timed out")
				}
			}
			wait()
			if u.busy() != tc.send || len(u.queued) != 0 {
				t.Fatalf("busy=%t queued=%v", u.busy(), u.queued)
			}
			if tc.send {
				u.cancel()
				wait()
				if u.editor.Text != "new draft" || len(u.log) < 2 || u.log[len(u.log)-2].String("text") != "queued prompt" {
					t.Fatal(u.editor.Text, u.log)
				}
			} else if u.editor.Text != "queued prompt\n\nnew draft" {
				t.Fatalf("lost draft: %q", u.editor.Text)
			}
			if len(a.TakePending()) != 0 || strings.Contains(files.Text(u.s.File("transcript.json")), "printf private") {
				t.Fatal("stale message or private shell output leaked")
			}
		})
	}
}
