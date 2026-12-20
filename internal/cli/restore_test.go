package cli

import (
	"os"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func rewindApp(t *testing.T) *app {
	t.Helper()
	t.Setenv("GOHAND_HOME", t.TempDir())
	u := &app{ctx: t.Context(), opts: options{dir: t.TempDir()}}
	c, err := config.New(u.opts.dir, true, nil, Item{"auth": "none", "api_base": "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := u.opts.start(session.Session{}, c)
	if err != nil {
		t.Fatal(err)
	}
	u.a, u.s, u.c = a, a.Session, c
	if err := os.Mkdir(u.s.File(".checkpoints"), 0700); err != nil {
		t.Fatal(err)
	}
	saveTurn(t, u.s, "first")
	return u
}

func saveTurn(t *testing.T, s session.Session, text string) {
	t.Helper()
	if err := files.WriteJSON(s.File(".checkpoints/"+text), Item{"provider": config.Responses, "items": []Item{}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("user", Item{"text": text, "checkpoint": text}); err != nil {
		t.Fatal(err)
	}
}

func TestRewindRejectsStaleConfirmation(t *testing.T) {
	u := rewindApp(t)
	u.rewind()
	u.key(termui.Enter)
	saveTurn(t, u.s, "another-writer")
	u.key(termui.Enter)
	if got := strings.Join(u.s.Prompts(), ","); got != "first,another-writer" {
		t.Fatalf("stale selection removed unpreviewed input; remaining=%q", got)
	}
}

func TestRewindRefusesNewSharedContext(t *testing.T) {
	u := rewindApp(t)
	u.rewind()
	u.key(termui.Enter)
	other, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.AddContext("shared while picker was open"); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if !strings.Contains(files.Text(u.s.File("transcript.json")), "shared while picker was open") {
		t.Fatal("rewind silently lost newly shared shell context")
	}
}

func TestConversationRewindChecksConcurrentManualEdit(t *testing.T) {
	u := rewindApp(t)
	u.rewind()
	u.key(termui.Enter)
	// The other editor finishes between the preview and confirmation. Edits to
	// transcript.json aren't recorded in history until the next model turn.
	transcript := u.s.File("transcript.json")
	if err := files.WriteJSON(transcript, Item{"items": []Item{{"type": "message", "role": "user", "content": "manual edit after preview"}}}); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if !strings.Contains(files.Text(transcript), "manual edit after preview") || len(u.s.Prompts()) != 1 {
		t.Fatalf("stale confirmation lost manual edit: transcript=%q prompts=%v", files.Text(transcript), u.s.Prompts())
	}
}

func TestRewindWithLegacyFileHistory(t *testing.T) {
	u := rewindApp(t)
	if err := u.s.Append("snapshot", Item{"before": "old", "after": "new", "label": "first"}); err != nil {
		t.Fatal(err)
	}
	u.rewind()
	u.key(termui.Enter)
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "Rewind conversation" || u.panel.Choices[1].Label != "Cancel" {
		t.Fatalf("unexpected rewind confirmation: %+v", u.panel)
	}
	u.key(termui.Down)
	u.key(termui.Enter)
	if len(u.s.Prompts()) != 1 {
		t.Fatal("cancelled rewind changed the conversation")
	}
	u.rewind()
	u.key(termui.Enter)
	if err := u.s.Append("auto_title", Item{"title": "New title"}); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if len(u.s.Prompts()) != 0 || u.editor.Text != "first" {
		t.Fatal("legacy file history prevented conversation rewind")
	}
}

func TestFileCommandsAreNotBuiltins(t *testing.T) {
	u := rewindApp(t)
	for _, cmd := range []string{"/diff", "/undo"} {
		if u.slash(cmd, "") {
			t.Errorf("unexpected built-in command: %s", cmd)
		}
	}
}
