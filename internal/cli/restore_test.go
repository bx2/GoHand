package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
