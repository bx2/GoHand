package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestCommandDisplay(t *testing.T) {
	for input, want := range map[string]int{
		"rg -n foo src": searchCmd, "cat > file <<'EOF'": runCmd, "cat a >> b": runCmd, "echo x | tee file": runCmd, "sed -i '' 's/a/b/' f": runCmd, "find . -name '*.pyc' -delete": runCmd, "cat a 2>/dev/null": readCmd, "head -5 f > /dev/null": readCmd, "grep -n x f 2>&1": searchCmd, "cd /x && ls -la": listCmd,
	} {
		if got := commandKind(input); got != want {
			t.Errorf("%s: %d != %d", input, got, want)
		}
	}
	var u app
	u.screen.Width = 80
	for i, cmd := range []string{"cd /x && ls -la", "cat a.txt", "pytest -q"} {
		out := "fine\n[exit 0, 0.1s]"
		if i == 2 {
			out = strings.Repeat("older output\n", 25) + "boom\n[exit 1, 2.0s]"
		}
		u.observe("tool_start", Item{"name": "bash", "id": i, "args": Item{"command": cmd}})
		u.observe("tool_end", Item{"id": i, "result": out})
	}
	folded := ansi.Strip(strings.Join(u.conversation(), "\n"))
	if !strings.Contains(folded, "Read 1 file, listed 1 directory, ran 1 shell command · 1 failed") || strings.Contains(folded, "cat a.txt") || !strings.Contains(folded, "+19 earlier lines") || !strings.Contains(folded, "boom") {
		t.Fatal(folded)
	}
	u.expanded = true
	full := ansi.Strip(strings.Join(u.conversation(), "\n"))
	if !strings.Contains(full, "cat a.txt") || strings.Count(full, "older output") != 25 {
		t.Fatal(full)
	}
}

func TestActivityAndFooter(t *testing.T) {
	now := time.Now()
	u := app{activity: "Running", running: "pytest -q tests", started: now.Add(-75 * time.Second), phase: now.Add(-8 * time.Second), queued: []queuedMessage{{Draft: "also look at the docs"}}}
	u.screen.Width = 60
	got := ansi.Strip(strings.Join(u.progress(now), "\n"))
	if got != " ● Running…  1m 15s · esc to interrupt\n │  $ pytest -q tests · 8s\n │  ↳ also look at the docs · at the next step" {
		t.Fatal(got)
	}
	u.c.Model = "gpt-6.1-sol"
	u.c.Effort = "high"
	u.c.Window = 100
	u.s.State.Context = 42
	u.s.State.Known = true
	u.s.State.Cost = 1.23
	u.s.State.Auth = "chatgpt"
	for _, w := range []int{20, 30, 40, 60, 80, 100, 120, 160} {
		u.screen.Width = w
		line := ansi.Strip(u.footer())
		if ansi.StringWidth(line) > w || (w >= 40) != strings.Contains(line, "42%") || (w >= 60) != strings.Contains(line, "? for shortcuts") || (w >= 80) != strings.Contains(line, "$1.23") || w == 80 && strings.Count(line, "━") != 16 {
			t.Errorf("%d: %s", w, line)
		}
		u.flash = "Copied 120 characters"
		if w >= 30 && !strings.Contains(u.footer(), u.flash) {
			t.Error(w, u.footer())
		}
		u.flash = ""
	}
}
