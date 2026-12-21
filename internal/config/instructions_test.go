package config

import (
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestInstructionPaths(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	for path, text := range map[string]string{
		Path("AGENTS.md"):                 "default instructions",
		Path("personal.md"):               "global instructions",
		Path("system.md"):                 "system instructions",
		filepath.Join(dir, "personal.md"): "wrong directory",
		filepath.Join(dir, "AGENTS.md"):   "project instructions",
	} {
		if err := files.Write(path, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	settings := obj.Object{"system_prompt_path": Path("system.md"), "global_agents_path": "personal.md"}
	c, err := New(dir, true, settings, obj.Object{"provider": "openrouter"})
	if err != nil {
		t.Fatal(err)
	}
	if system, err := c.SessionPrompt(); err != nil || system != "system instructions" {
		t.Fatal(system, err)
	}
	for _, trusted := range []bool{false, true} {
		c.Project = trusted
		block, err := ContextBlock(c, "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(block, "global instructions") != 1 || strings.Contains(block, "default instructions") || strings.Contains(block, "project instructions") != trusted {
			t.Fatal(block)
		}
	}
	c.GlobalAgentsPath = ""
	if block, err := ContextBlock(c, ""); err != nil || !strings.Contains(block, "default instructions") {
		t.Fatal(block, err)
	}
}

func TestInvalidInstructionPath(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	if err := files.Write(Path("empty"), []byte(" \n")); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"system_prompt_path", "global_agents_path"} {
		for _, path := range []string{"missing", "empty", Home()} {
			c, err := New(t.TempDir(), false, obj.Object{key: path}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.SessionPrompt(); err == nil || !strings.Contains(err.Error(), "globals."+strings.TrimPrefix(key, "global_")) || !strings.Contains(err.Error(), path) {
				t.Errorf("%s=%q: %v", key, path, err)
			}
		}
	}
}
