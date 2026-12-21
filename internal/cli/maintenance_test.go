package cli

import (
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
)

func TestDoctorInstructions(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", config.Home())
	check := func(c config.Config, system, agents string) {
		t.Helper()
		got := map[string]string{}
		doctorInstructions(c, func(mark, label, detail string) { got[label] = mark + " " + detail })
		if got["SYSTEM.md"] != system || got["global AGENTS.md"] != agents {
			t.Fatal(got)
		}
	}
	check(config.Config{}, "✓ built-in system prompt", "✓ no global instructions")
	for _, name := range []string{"AGENTS.md", "system", "personal"} {
		if err := files.Write(config.Path(name), []byte("private")); err != nil {
			t.Fatal(err)
		}
	}
	check(config.Config{}, "✓ built-in system prompt", "✓ default: "+config.Path("AGENTS.md"))
	check(config.Config{SystemPromptPath: "system", GlobalAgentsPath: "~/personal"}, "✓ override: "+config.Path("system"), "✓ override: "+config.Path("personal"))
	var failures int
	doctorInstructions(config.Config{SystemPromptPath: "missing", GlobalAgentsPath: "missing"}, func(mark, label, detail string) {
		if mark != "✗" || !strings.Contains(detail, "missing") || !strings.Contains(detail, "; using ") {
			t.Fatal(label, detail)
		}
		failures++
	})
	if failures != 2 {
		t.Fatal(failures)
	}
}
