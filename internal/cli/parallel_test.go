package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestParallelActivity(t *testing.T) {
	var u app
	u.screen.Width = 80
	view := func() string { return ansi.Strip(strings.Join(u.conversation(), "\n")) }
	call := Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "cat file"}, {"command": "build"}}}}
	failed := Item{"result": "broken\n[exit 2, 0.1s]"}
	u.observe("tool_start", call)
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, failed}})
	u.expanded = true
	if got := view(); !strings.Contains(u.activity, "1/2 done") || !strings.Contains(got, "running") || !strings.Contains(got, "exit 2") || !strings.Contains(got, "broken") {
		t.Fatal(u.activity, got)
	}
	u.observe("tool_end", call.With(Item{"results": []Item{{"result": "hello\n[exit 0, 0.2s]"}, failed}}))
	u.expanded = false
	if got := view(); !strings.Contains(got, "Ran 2 commands in parallel · 1 failed") || !strings.Contains(got, "broken") || strings.Contains(got, "hello") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := view(); !strings.Contains(got, "cat file") || !strings.Contains(got, "hello") || strings.Count(got, "broken") != 1 || strings.Index(got, "hello") > strings.Index(got, "broken") {
		t.Fatal(got)
	}
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": "invalid batch"}))
	u.observe("tool_start", call)
	u.push("interrupt", "")
	if got := view(); !strings.Contains(got, "invalid batch") || !strings.Contains(got, "Stopped 2 commands") {
		t.Fatal(got)
	}
}
