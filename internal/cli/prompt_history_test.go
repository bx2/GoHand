package cli

import (
	"os"
	"testing"

	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestPromptHistoryStaysInSession(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	for _, msg := range []Item{
		{"text": "first"},
		{"text": "queued", "queued": true},
		{"text": "shared shell output", "context_only": true},
	} {
		if err := u.s.Append("user", msg); err != nil {
			t.Fatal(err)
		}
	}
	// Even a newer session in the very same project must not supply prompts.
	other, err := session.Create(u.c, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Append("user", Item{"text": "unrelated"}); err != nil {
		t.Fatal(err)
	}
	saved, err := session.Open(u.s.Path)
	if err != nil {
		t.Fatal(err)
	}
	u.open(saved, false, false)
	// Navigation and search should still work without reopening the log.
	path := saved.File(session.HistoryFile)
	if err := os.Rename(path, path+".unavailable"); err != nil {
		t.Fatal(err)
	}
	u.editor.Set("draft")
	for _, step := range []struct{ key, want string }{
		{termui.Up, "queued"}, {termui.Up, "first"}, {termui.Up, "first"},
		{termui.Down, "queued"}, {termui.Down, "draft"},
	} {
		u.key(step.key)
		if u.editor.Text != step.want {
			t.Fatalf("after %q got %q, want %q", step.key, u.editor.Text, step.want)
		}
	}
	u.key("\x12") // Ctrl+R
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "queued" || u.panel.Choices[1].Label != "first" {
		t.Fatalf("unexpected history picker: %+v", u.panel)
	}
	u.key(termui.Esc)
	if err := os.Rename(path+".unavailable", path); err != nil {
		t.Fatal(err)
	}
	u.slash("/new", "")
	u.key(termui.Up)
	if u.s.ID == saved.ID || u.editor.Text != "" {
		t.Fatal("new session inherited prompt history")
	}
}

func TestPromptHistoryAfterRewind(t *testing.T) {
	u := rewindApp(t)
	saveTurn(t, u.s, "second")
	u.reloadHistory()
	u.key(termui.Up)
	u.key(termui.Down)
	u.rewind()
	u.key(termui.Enter) // before second
	u.key(termui.Enter) // conversation only
	u.key(termui.Up)
	if u.editor.Text != "first" {
		t.Fatalf("expected the last retained prompt, got %q", u.editor.Text)
	}
	u.key(termui.Down)
	if u.editor.Text != "second" {
		t.Fatalf("lost the draft restored by rewind: %q", u.editor.Text)
	}
}
