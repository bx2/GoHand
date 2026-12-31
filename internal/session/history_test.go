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

func TestForkRequiresSavedPrompt(t *testing.T) {
	s := newSession(t)
	if err := os.Remove(s.File("prompt.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fork(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fork with missing prompt: %v", err)
	}
	entries, err := os.ReadDir(config.Path("sessions"))
	if err != nil || len(entries) != 1 || entries[0].Name() != s.ID {
		t.Fatalf("sessions after failed fork: %v, %v", entries, err)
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
	if err := os.Mkdir(s.File("snapshots.git"), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(b.File("snapshots.git")); !os.IsNotExist(err) {
		t.Fatalf("fork copied a legacy file snapshot store: %v", err)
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

func TestExportPreservesDestinationOnHistoryReadError(t *testing.T) {
	s := newSession(t)
	if err := s.Append("user", Event{"text": "original"}); err != nil {
		t.Fatal(err)
	}
	path := s.File("saved.md")
	if err := files.Write(path, []byte("prior export")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.File(HistoryFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Export(path, ""); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("export with missing history: %v", err)
	}
	if got := files.Text(path); got != "prior export" {
		t.Errorf("overwrote prior export with %q", got)
	}
	fresh := s.File("new.html")
	if _, err := s.ExportNew(fresh); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("new export with missing history: %v", err)
	}
	if _, err := os.Stat(fresh); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected new export: %v", err)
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

func TestForkKeepsNumericEventFields(t *testing.T) {
	s := newSession(t)
	if err := s.Append("notice", Event{"value": int64(9007199254740993)}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files.Text(b.File(HistoryFile)), "9007199254740993") {
		t.Fatal("changed event")
	}
}

func TestSaveLevelAfterScopeChange(t *testing.T) {
	s := newSession(t)
	c, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	c.OptionScope = "codex"
	c.ModelOptions = Event{"openai:" + c.Model: Event{"reasoning_effort": "high", "context_window": 500000}}
	if err := s.SaveConfig(c); err != nil {
		t.Fatal(err)
	}
	c, err = s.Config()
	if err != nil || c.OptionScope != "openai" {
		t.Fatal(err, c.OptionScope)
	}
	c.Effort = "low"
	if err = s.SaveLevel(c, "reasoning_effort"); err != nil {
		t.Fatal(err)
	}
	again, err := s.Config()
	if err != nil || again.Effort != "low" || again.Window != 500000 {
		t.Fatal(err, again.Effort, again.Window)
	}
}
