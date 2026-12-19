package cli

import (
	"os"
	"testing"

	"gohand/internal/files"
	"gohand/internal/snapshot"
	"gohand/internal/termui"
)

func TestCombinedRewindKeepsFilesOnRecoveryWriteError(t *testing.T) {
	u, path := previewCombinedRewind(t)
	// Force a deterministic write error even under privileged test runners.
	if err := os.Mkdir(u.s.File(".last-good.json"), 0700); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if len(u.log) == 0 || u.log[len(u.log)-1].String("type") != "error" {
		t.Fatalf("expected a write error, got %v", u.log)
	}
	if files.Text(path) != "contents" || len(snapshot.Entries(u.s)) != 1 || len(u.s.Prompts()) != 1 {
		t.Errorf("partial rewind: file=%q snapshots=%d prompts=%v", files.Text(path), len(snapshot.Entries(u.s)), u.s.Prompts())
	}
	if _, err := os.Stat(u.s.File("transcript.json")); !os.IsNotExist(err) || u.a.First() {
		t.Errorf("changed transcript or first-turn state despite failure: %v, first=%t", err, u.a.First())
	}
}

func TestRestoreAfterHistoryAppendFailure(t *testing.T) {
	for _, op := range []string{"combined", "undo"} {
		t.Run(op, func(t *testing.T) {
			u, path := previewCombinedRewind(t)
			u.key(termui.Esc)
			if err := u.a.AddContext("must survive"); err != nil {
				t.Fatal(err)
			}
			prompt := u.s.File("transcript.json")
			fallback := u.s.File(".last-good.json")
			log := u.s.File("session.jsonl")
			before, good, history := files.Text(prompt), files.Text(fallback), files.Text(log)
			if before == "" || good == "" || history == "" {
				t.Fatal("incomplete fixture")
			}
			// The log remains readable for refresh, but Append uses O_NOFOLLOW.
			if err := os.Rename(log, log+".original"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(log+".original", log); err != nil {
				t.Fatal(err)
			}
			confirm := func() {
				t.Helper()
				if op == "undo" {
					u.undo()
					u.key(termui.Down)
				} else {
					u.rewind()
					u.key(termui.Enter)
				}
				u.key(termui.Enter)
			}
			confirm()
			if len(u.log) == 0 || u.log[len(u.log)-1].String("type") != "error" {
				t.Fatal("expected history write error", u.log)
			}
			if files.Text(path) != "contents" || files.Text(prompt) != before || files.Text(fallback) != good || files.Text(log) != history || len(u.a.Items()) != 1 {
				t.Fatalf("failed restore changed project=%q transcript=%t recovery=%t history=%t context items=%d", files.Text(path), files.Text(prompt) != before, files.Text(fallback) != good, files.Text(log) != history, len(u.a.Items()))
			}
			if err := os.Rename(log+".original", log); err != nil {
				t.Fatal(err)
			}
			confirm()
			if _, err := os.Stat(path); !os.IsNotExist(err) || len(snapshot.Entries(u.s)) != 0 || (len(u.s.Prompts()) == 0) != (op == "combined") {
				t.Fatal("retry failed", err, u.log)
			}
		})
	}
}
