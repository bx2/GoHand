package config

import (
	"os"
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestPersonalSettingsRequireAbsoluteHome(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".gohand", 0700); err != nil {
		t.Fatal(err)
	}
	hooks := obj.Object{"on_session_start": "project-only"}
	if err := files.WriteJSON(".gohand/config.json", obj.Object{"hooks": hooks}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ home, app string }{{"", ""}, {".", ""}, {t.TempDir(), ".gohand"}} {
		t.Setenv("HOME", tc.home)
		t.Setenv("GOHAND_HOME", tc.app)
		if err := Init(); err == nil {
			t.Errorf("%+v: initialized %q as personal home", tc, Home())
		}
		if settings, err := Load(); err == nil {
			t.Errorf("%+v: loaded project settings as personal: %v", tc, settings)
		}
		if err := Save(nil); err == nil {
			t.Errorf("%+v: updated project settings as personal", tc)
		}
	}
}

func TestPersonalSkillsIgnoreProjectWithoutHome(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", "")
	t.Setenv("GOHAND_HOME", t.TempDir())
	if err := os.MkdirAll(".agents/skills/project", 0700); err != nil {
		t.Fatal(err)
	}
	if err := files.Write(".agents/skills/project/SKILL.md", []byte("project-only")); err != nil {
		t.Fatal(err)
	}
	if skills := Skills(dir, false); len(skills) != 0 {
		t.Fatalf("loaded project skills as personal: %v", skills)
	}
}

func TestTildeInstructionsRequireAbsoluteHome(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", ".")
	t.Setenv("GOHAND_HOME", t.TempDir())
	if err := files.Write("AGENTS.md", []byte("project-only")); err != nil {
		t.Fatal(err)
	}
	if path, err := CheckInstruction("globals.agents_path", "~/AGENTS.md"); err == nil {
		t.Fatalf("resolved personal instructions to %q", path)
	}
}
