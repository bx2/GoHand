package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestParallelProgress(t *testing.T) {
	u := screenApp(t)
	call := Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{
		{"command": "go test ./...", "description": "Run tests"},
		{"command": "git status", "description": "Check\n\x1b[31mworking tree\x1b[0m"},
	}}}
	u.observe("tool_start", call)
	const children = `
 │  ├─ Run tests
 │  ╰─ Check working tree`
	check := func(verb, first, second string) {
		t.Helper()
		rows := u.conversation()
		if visibleLines(rows) != " ├─ "+verb+" 2 commands in parallel"+children || !strings.Contains(rows[1], first+"Run tests") || !strings.Contains(rows[2], second+"Check working tree") {
			t.Fatalf("progress: %q", rows)
		}
	}
	check("Running", accent, accent)
	done := Item{"result": "nothing to commit\n[exit 0, 0.1s]"}
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, done}})
	check("Running", accent, good)
	palette(true)
	check("Running", accent, good)
	u.expanded = true
	if got := visibleLines(u.conversation()); !strings.Contains(got, " │  ├─ Run tests\n │  │    $ go test ./...") || !strings.Contains(got, " │  ╰─ Check working tree\n │       $ git status") || !strings.Contains(got, " │         nothing to commit") {
		t.Fatal(got)
	}
	u.expanded = false
	u.observe("tool_end", call.With(Item{"results": []Item{{"result": "pass\n[exit 0, 1.0s]"}, done}}))
	check("Ran", good, good)
	u.push("assistant", "All done.")
	if got := visibleLines(u.conversation()); !strings.Contains(got, children+"\n\n ├─ All done.") {
		t.Fatal(got)
	}
}

func TestParallelProgressNoColor(t *testing.T) {
	u := screenApp(t)
	t.Setenv("NO_COLOR", "1")
	palette(false)
	u.observe("tool_start", Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{
		{"description": "Build"}, {"description": "Test"}, {"description": "Lint"},
	}}})
	u.observe("parallel_progress", Item{"id": "batch", "done": 2, "results": []Item{
		{"result": "[exit 0, 0.1s]"}, nil, {"result": "[exit 2, 0.1s]"},
	}})
	rows := u.conversation()
	if got := strings.Join(rows, "\n"); strings.Contains(got, "[38;") || !strings.Contains(got, " │  ├─ done: Build\n │  ├─ running: Test\n │  ╰─ failed: Lint") {
		t.Fatalf("plain progress: %q", rows)
	}
	u.push("interrupt", "")
	if got := visibleLines(u.conversation()); !strings.Contains(got, " │  ├─ done: Build\n │  ├─ stopped: Test\n │  ╰─ failed: Lint") || strings.Contains(got, "running:") {
		t.Fatal(got)
	}
}

func TestParallelActivity(t *testing.T) {
	u := screenApp(t)
	view := func() string { return visibleLines(u.conversation()) }
	call := Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "cat file"}, {"command": "build"}}}}
	failed := Item{"result": "broken\n[exit 2, 0.1s]"}
	u.observe("tool_start", call)
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, failed}})
	if got := strings.Join(u.conversation(), "\n"); !strings.Contains(got, accent+"Command 1") || !strings.Contains(got, bad+"Command 2") || !strings.Contains(got, "broken") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := view(); !strings.Contains(u.activity, "1/2 done") || !strings.Contains(got, "running") || !strings.Contains(got, "exit 2") || !strings.Contains(got, "broken") {
		t.Fatal(u.activity, got)
	}
	u.observe("tool_end", call.With(Item{"results": []Item{{"result": "hello\n[exit 0, 0.2s]"}, failed}}))
	u.expanded = false
	if got := view(); !strings.Contains(got, "Ran 2 commands in parallel · 1 failed") || !strings.Contains(got, " │  ╰─ Command 2\n │       $ build") || !strings.Contains(got, "broken") || strings.Contains(got, "hello") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := view(); !strings.Contains(got, "cat file") || !strings.Contains(got, "hello") || strings.Count(got, "broken") != 1 || strings.Index(got, "hello") > strings.Index(got, "broken") {
		t.Fatal(got)
	}
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": "invalid batch"}))
	u.expanded = false
	u.observe("tool_start", call)
	u.push("interrupt", "")
	if got := view(); !strings.Contains(got, "invalid batch") || !strings.Contains(got, "Stopped 2 commands") || strings.Count(got, "Command 1") != 2 {
		t.Fatal(got)
	}
}

func TestParallelSavedTimeline(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 38
	u.log = []Item{
		{"type": "user", "text": "Check the project"},
		{"type": "tool_call", "name": "parallel", "id": "batch", "args": Item{"commands": []any{
			Item{"command": "make", "description": "Build the project and check all dependencies"},
			Item{"command": "go test", "description": "Run tests"},
		}}},
		{"type": "tool_result", "id": "batch", "results": []any{
			Item{"result": "broken\n[exit 2, 0.1s]"}, Item{"result": "pass\n[exit 0, 0.3s]"},
		}},
		{"type": "assistant", "text": "Build failed."},
		{"type": "finish", "outcome": "replied"},
	}
	rows := u.conversation()
	for _, row := range rows {
		if ansi.StringWidth(row) > u.screen.Width {
			t.Fatalf("too wide: %q", row)
		}
	}
	got := visibleLines(rows)
	if !strings.Contains(got, " │  ├─ Build the project and check all\n │  │  dependencies\n │  │    $ make") || !strings.Contains(got, " │  │      broken\n │  ╰─ Run tests\n │\n ├─ Build failed.\n │\n ╰─ ✓ Done") {
		t.Fatal(got)
	}
}
