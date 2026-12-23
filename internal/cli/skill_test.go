package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gohand/internal/config"
)

func TestSkillSlashMenu(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".agents", "skills", "help")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(path, []byte("Help instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	u := &app{}
	u.resetMenu()
	u.editor.Set("/help")
	u.refreshMenu()
	if len(u.menu) != 2 || u.menu[0].Label != "/help" || u.menu[1].Label != "/skill:help" {
		t.Fatalf("/help: %v", u.menu)
	}
	u.editor.Set("/skill:help")
	u.refreshMenu()
	if len(u.menu) != 1 || u.menu[0].Label != "/skill:help" {
		t.Fatalf("/skill:help: %v", u.menu)
	}
	got, ok := config.Expand(u.c, "/skill:help me")
	if !ok || !strings.Contains(got, "`help` skill: read "+path) || !strings.HasSuffix(got, "\n\nme") {
		t.Fatalf("expanded skill: %q", got)
	}
}

func TestSlashMenuRanking(t *testing.T) {
	u := &app{commands: []choice{
		{Label: "/skill:review-code"},
		{Label: "/skill:rvwc"},
		{Label: "/rvwc-run"},
		{Label: "/rcwv"},
	}}
	u.editor.Set("/RVWC")
	u.refreshMenu()
	want := []choice{u.commands[2], u.commands[1], u.commands[0]}
	if !slices.Equal(u.menu, want) {
		t.Fatalf("got %v, want %v", u.menu, want)
	}
}
