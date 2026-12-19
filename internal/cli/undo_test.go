package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/snapshot"
	"gohand/internal/termui"
)

func TestUndoRefusesPathsMissingFromConfirmation(t *testing.T) {
	u := rewindApp(t)
	store := snapshot.New(u.c.Dir)
	edit := func(name, value string) {
		t.Helper()
		if err := files.Write(filepath.Join(u.c.Dir, name), []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	edit("hidden.txt", "before\n")
	before, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	edit("hidden.txt", "after\n")
	edit("shown.txt", "added\n")
	after, err := store.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := u.s.Append("snapshot", Item{"before": before, "after": after, "label": "first"}); err != nil {
		t.Fatal(err)
	}
	edit("hidden.txt", "before\n")
	u.undo()
	last := u.log[len(u.log)-1].String("text")
	if u.panel == nil || !strings.Contains(last, "shown.txt") || strings.Contains(last, "hidden.txt") {
		t.Fatal("wrong preview", last)
	}
	edit("hidden.txt", "after\n")
	u.key(termui.Down)
	u.key(termui.Enter)
	if got := files.Text(filepath.Join(u.c.Dir, "hidden.txt")); got != "after\n" || !files.Exists(filepath.Join(u.c.Dir, "shown.txt")) || len(snapshot.Entries(u.s)) != 1 {
		t.Fatalf("confirmed only shown.txt but restore changed hidden.txt to %q and left %d checkpoints", got, len(snapshot.Entries(u.s)))
	}
}
