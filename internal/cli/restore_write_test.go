package cli

import (
	"os"
	"testing"

	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestRewindKeepsContextOnRecoveryWriteError(t *testing.T) {
	u := rewindApp(t)
	u.rewind()
	u.key(termui.Enter)
	if err := os.Mkdir(u.s.File(session.RecoveryFile), 0700); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if len(u.log) == 0 || u.log[len(u.log)-1].String("type") != "error" {
		t.Fatalf("expected a write error, got %v", u.log)
	}
	if len(u.s.Prompts()) != 1 {
		t.Errorf("partial rewind: prompts=%v", u.s.Prompts())
	}
	if _, err := os.Stat(u.s.File(session.TranscriptFile)); !os.IsNotExist(err) || u.a.First() {
		t.Errorf("changed transcript or first-turn state despite failure: %v, first=%t", err, u.a.First())
	}
}

func TestRewindAfterHistoryAppendFailure(t *testing.T) {
	u := rewindApp(t)
	if err := u.a.AddContext("must survive"); err != nil {
		t.Fatal(err)
	}
	prompt := u.s.File(session.TranscriptFile)
	fallback := u.s.File(session.RecoveryFile)
	log := u.s.File(session.HistoryFile)
	before, good, history := files.Text(prompt), files.Text(fallback), files.Text(log)
	if before == "" || good == "" || history == "" {
		t.Fatal("incomplete fixture")
	}
	if err := os.Rename(log, log+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(log+".original", log); err != nil {
		t.Fatal(err)
	}
	confirm := func() {
		u.rewind()
		u.key(termui.Enter)
		u.key(termui.Enter)
	}
	confirm()
	if len(u.log) == 0 || u.log[len(u.log)-1].String("type") != "error" {
		t.Fatal("expected history write error", u.log)
	}
	if files.Text(prompt) != before || files.Text(fallback) != good || files.Text(log) != history || len(u.a.Items()) != 1 {
		t.Fatalf("failed rewind changed transcript=%t recovery=%t history=%t context items=%d", files.Text(prompt) != before, files.Text(fallback) != good, files.Text(log) != history, len(u.a.Items()))
	}
	if err := os.Rename(log+".original", log); err != nil {
		t.Fatal(err)
	}
	confirm()
	if len(u.s.Prompts()) != 0 || len(u.a.Items()) != 0 {
		t.Fatal("retry failed", u.log)
	}
}
