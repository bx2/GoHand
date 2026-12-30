package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestExpandedOutputRedraw(t *testing.T) {
	u := &app{expanded: true}
	u.screen.Width = 80
	u.log = []Item{
		{"type": "tool_call", "id": "a", "name": "bash", "args": Item{"command": "cat file"}},
		{"type": "tool_result", "id": "a", "name": "bash", "result": strings.Repeat("sample output line\n", 520) + "[exit 0, 0.1s]"},
		{"type": "tool_call", "id": "b", "name": "bash", "args": Item{"command": "make"}},
	}
	u.toolPos = len(u.log)
	u.tail = "building"
	first := u.layout()
	if next := u.layout(); !slices.Equal(first.rows, next.rows) || !slices.Equal(first.runs, next.runs) {
		t.Fatal("redraw changed the output or copy positions")
	}
	u.tail = "linking"
	u.log = append([]Item{{"type": "notice", "text": "before"}}, u.log...)
	u.toolPos++
	check := func() {
		t.Helper()
		got := u.layout()
		fresh := &app{expanded: true, log: u.log, tail: u.tail}
		fresh.toolPos = u.toolPos
		fresh.screen.Width = u.screen.Width
		want := fresh.layout()
		if !slices.Equal(got.rows, want.rows) || !slices.Equal(got.runs, want.runs) || strings.Contains(strings.Join(got.rows, "\n"), "linking") {
			t.Fatal("stale output, tail or copy positions")
		}
	}
	check()
	u.screen.Width = 16
	check()
	u.expanded = false
	u.layout()
	if len(u.outputs.blocks) != 0 {
		t.Fatal("folding retained the expanded output")
	}
}
