package session

import (
	"errors"
	"os"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
)

func newSession(t *testing.T) Session {
	t.Helper()
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Create(c, true, "instructions")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInterruptedWriteAndIndependentHistory(t *testing.T) {
	s := newSession(t)
	path := s.File(HistoryFile)
	if err := s.Append("user", Event{"text": "original"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","text":`)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	prior := files.Text(path)
	line := strings.Repeat("🍎", 25000)
	if err = s.Append("assistant", Event{"text": line}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(files.Text(path), prior+"\n") {
		t.Fatal("modified the original log")
	}
	if err = files.Write(s.File("transcript.json"), []byte("not json")); err != nil {
		t.Fatal(err)
	}
	s, err = Open(s.Path)
	if err != nil || s.Title != "original" {
		t.Fatal(s.Title, err)
	}
	if got := s.Visible(); len(got) != 2 || got[1].String("text") != line {
		t.Fatal("lost the next entry")
	}
	if !strings.Contains(s.Report(false), line) {
		t.Fatal("export depends on transcript")
	}
}

func TestLocksAndForkIsolation(t *testing.T) {
	s := newSession(t)
	lock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Fork(); !errors.Is(err, files.ErrBusy) {
		t.Fatal(err)
	}
	if err = s.Remove(false); !errors.Is(err, files.ErrBusy) {
		t.Fatal(err)
	}
	lock.Close()
	if err = s.Append("user", Event{"text": "first"}); err != nil {
		t.Fatal(err)
	}
	s, err = Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if b.CacheID == s.CacheID || b.Title != "first (branch)" {
		t.Fatal(b.Title)
	}
	if err = b.Append("assistant", Event{"text": "<script>"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.Report(false), "<script>") || strings.Contains(b.Report(true), "<script>") || !strings.Contains(b.Report(true), "&lt;script&gt;") {
		t.Fatal("invalid export")
	}
}

func TestSelfContainedExport(t *testing.T) {
	s := newSession(t)
	if err := s.Append("user", Event{"text": "<script>bad()</script>", "attachments": []Event{{"image_url": "data:image/png;base64,AAAA"}, {"image_url": "https://example.invalid/a.png"}}}); err != nil {
		t.Fatal(err)
	}
	report := s.Report(true)
	for _, want := range []string{"img{max-width:100%;", "data:image/png;base64,AAAA", "&lt;script&gt;"} {
		if !strings.Contains(report, want) {
			t.Error(want)
		}
	}
	for _, bad := range []string{"%!", "<script>", "example.invalid"} {
		if strings.Contains(report, bad) {
			t.Error(bad)
		}
	}
}

func TestStaleSessionCannotDiscardOrForkStaleState(t *testing.T) {
	s := newSession(t)
	writer := s
	writer.State.Turn, writer.State.Calls, writer.State.Hash = 1, 2, "current"
	if err := writer.Append("user", Event{"text": "saved elsewhere"}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Append("finish", Event{"state": writer.State}); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if branch.State != writer.State || branch.Title != "saved elsewhere (branch)" {
		t.Fatalf("stale fork: %+v", branch)
	}
	if err = s.DiscardEmpty(); err != nil {
		t.Fatal(err)
	}
	if restored, err := Open(s.Path); err != nil || restored.State != writer.State {
		t.Fatal("lost saved session", err)
	}
}

func TestDiscardEmptyProtectsBusyOrEditedSessions(t *testing.T) {
	s := newSession(t)
	lock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	err = s.DiscardEmpty()
	lock.Close()
	if !errors.Is(err, files.ErrBusy) {
		t.Fatal(err)
	}
	if err = s.DiscardEmpty(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(s.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("still active", err)
	}
	if !files.Exists(config.Path("trash", s.ID, HistoryFile)) {
		t.Fatal("not in trash")
	}
	s = newSession(t)
	if err = files.Write(s.File("transcript.json"), []byte(`{"items":[{"text":"draft"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.DiscardEmpty(); err != nil || !files.Exists(s.File("transcript.json")) {
		t.Fatal("discarded edited transcript", err)
	}
}
