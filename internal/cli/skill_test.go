package cli

import (
	"os"
	"path/filepath"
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
	for _, label := range []string{"/help", "/skill:help"} {
		u.editor.Set(label)
		u.refreshMenu()
		if len(u.menu) != 1 || u.menu[0].Label != label {
			t.Fatalf("%s: %v", label, u.menu)
		}
	}
	got, ok := config.Expand(u.c, "/skill:help me")
	if !ok || !strings.Contains(got, "`help` skill: read "+path) || !strings.HasSuffix(got, "\n\nme") {
		t.Fatalf("expanded skill: %q", got)
	}
}
