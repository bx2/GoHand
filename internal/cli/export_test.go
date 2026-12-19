package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestInteractiveExportUsesSessionDirectory(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	launch := t.TempDir()
	t.Chdir(launch)
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, "instructions")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("notes.md", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	u := &app{s: s, c: c}
	u.slash("/export", "notes.md")
	path := filepath.Join(c.Dir, "notes.md")
	if files.Text("notes.md") != "keep" || !strings.Contains(files.Text(path), s.ID) {
		t.Fatal("wrong export destination")
	}
	absolute := filepath.Join(launch, "notes.md")
	u.slash("/export", absolute)
	if u.panel == nil {
		t.Fatal("missing overwrite confirmation")
	}
	u.key(termui.Enter)
	if files.Text(absolute) != "keep" {
		t.Fatal("overwrote existing file by default")
	}
	u.slash("/export", absolute)
	u.key(termui.Down)
	u.key(termui.Enter)
	if !strings.Contains(files.Text(absolute), s.ID) {
		t.Fatal("did not honor confirmed absolute path")
	}
	u.slash("/export", "")
	if !files.Exists(filepath.Join(c.Dir, "session-"+s.ID+".html")) {
		t.Fatal("missing default export")
	}
}
