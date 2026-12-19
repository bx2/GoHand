package cli

import (
	"strings"
	"testing"
)

func TestParallelProgress(t *testing.T) {
	u := screenApp(t)
	call := Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{
		{"command": "go test ./...", "description": "Run tests"},
		{"command": "git status", "description": "Check\n\x1b[31mworking tree\x1b[0m"},
	}}}
	u.observe("tool_start", call)
	const want = ` ├─ Running 2 commands in parallel
 │    Run tests
 │    Check working tree`
	check := func(second string) {
		t.Helper()
		rows := u.conversation()
		if visibleLines(rows) != want || !strings.Contains(rows[1], accent+"Run tests") || !strings.Contains(rows[2], second+"Check working tree") {
			t.Fatalf("progress: %q", rows)
		}
	}
	check(accent)
	done := Item{"result": "nothing to commit\n[exit 0, 0.1s]"}
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, done}})
	check(good)
	palette(true)
	check(good)
	u.expanded = true
	if got := visibleLines(u.conversation()); !strings.Contains(got, "$ go test ./...") || !strings.Contains(got, "nothing to commit") || strings.Contains(got, "Check working tree") {
		t.Fatal(got)
	}
	u.expanded = false
	u.observe("tool_end", call.With(Item{"results": []Item{{"result": "pass\n[exit 0, 1.0s]"}, done}}))
	if got := visibleLines(u.conversation()); got != " ├─ Ran 2 commands in parallel" {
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
	if got := strings.Join(rows, "\n"); strings.Contains(got, "[38;") || !strings.Contains(got, "done: Build\n │    running: Test\n │    failed: Lint") {
		t.Fatalf("plain progress: %q", rows)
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
	if got := view(); !strings.Contains(got, "Ran 2 commands in parallel · 1 failed") || !strings.Contains(got, "broken") || strings.Contains(got, "hello") || strings.Contains(got, "Command 2") {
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
	if got := view(); !strings.Contains(got, "invalid batch") || !strings.Contains(got, "Stopped 2 commands") || strings.Contains(got, "Command 1") {
		t.Fatal(got)
	}
}
