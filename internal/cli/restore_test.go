package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/snapshot"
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

func previewCombinedRewind(t *testing.T) (*app, string) {
	t.Helper()
	u := rewindApp(t)
	store := snapshot.New(u.c.Dir)
	before, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(u.c.Dir, "new.txt")
	if err = files.Write(path, []byte("contents")); err != nil {
		t.Fatal(err)
	}
	after, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err = u.s.Append("snapshot", Item{"before": before, "after": after, "label": "first"}); err != nil {
		t.Fatal(err)
	}
	u.rewind()
	u.key(termui.Enter)
	if u.panel == nil || len(u.panel.Choices) != 3 {
		t.Fatal("missing combined rewind choice")
	}
	return u, path
}

func TestCombinedRewindChecksContextBeforeChangingFiles(t *testing.T) {
	u, path := previewCombinedRewind(t)
	if err := os.Remove(u.s.File(".checkpoints/first")); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if files.Text(path) != "contents" || len(snapshot.Entries(u.s)) != 1 || len(u.s.Prompts()) != 1 {
		t.Fatalf("partially applied rewind: file=%q snapshots=%d prompts=%v", files.Text(path), len(snapshot.Entries(u.s)), u.s.Prompts())
	}
}

func TestCombinedRewindKeepsContextOnFileConflict(t *testing.T) {
	u, path := previewCombinedRewind(t)
	if err := files.Write(path, []byte("user edit")); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if files.Text(path) != "user edit" || len(snapshot.Entries(u.s)) != 1 || len(u.s.Prompts()) != 1 {
		t.Fatalf("partially applied rewind: file=%q snapshots=%d prompts=%v", files.Text(path), len(snapshot.Entries(u.s)), u.s.Prompts())
	}
}

func TestCodeOnlyRewindRefusesReplacedTurn(t *testing.T) {
	u := rewindApp(t)
	u.rewind()
	// Another terminal replaces the selected turn while the first picker is open.
	other, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Rewind(0); err != nil {
		t.Fatal(err)
	}
	saveTurn(t, u.s, "replacement")
	store := snapshot.New(u.c.Dir)
	before, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(u.c.Dir, "replacement.txt")
	if err := files.Write(path, []byte("new turn")); err != nil {
		t.Fatal(err)
	}
	after, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := u.s.Append("snapshot", Item{"before": before, "after": after, "label": "replacement"}); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if u.panel != nil && len(u.panel.Choices) == 3 {
		u.key(termui.Down)
		u.key(termui.Down)
		u.key(termui.Enter)
	}
	if files.Text(path) != "new turn" || len(snapshot.Entries(u.s)) != 1 {
		t.Fatalf("code-only rewind of first removed replacement: file=%q checkpoints=%d", files.Text(path), len(snapshot.Entries(u.s)))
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

func TestCodeOnlyRewindAfterTitleKeepsConversation(t *testing.T) {
	u, path := previewCombinedRewind(t)
	if err := u.s.Append("auto_title", Item{"title": "New title"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(u.s.File(".checkpoints/first")); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Down)
	u.key(termui.Down)
	u.key(termui.Enter)
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(snapshot.Entries(u.s)) != 0 || strings.Join(u.s.Prompts(), ",") != "first" {
		t.Fatalf("file-only restore failed: err=%v prompts=%v", err, u.s.Prompts())
	}
}

func TestConversationRewindChecksConcurrentManualEdit(t *testing.T) {
	u, path := previewCombinedRewind(t)
	// The other editor finishes between the preview and confirmation. Edits to
	// transcript.json aren't recorded in history until the next model turn.
	transcript := u.s.File("transcript.json")
	if err := files.WriteJSON(transcript, Item{"items": []Item{{"type": "message", "role": "user", "content": "manual edit after preview"}}}); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if !strings.Contains(files.Text(transcript), "manual edit after preview") || files.Text(path) != "contents" || len(u.s.Prompts()) != 1 {
		t.Fatalf("stale confirmation lost manual edit: transcript=%q file=%q prompts=%v", files.Text(transcript), files.Text(path), u.s.Prompts())
	}
}
