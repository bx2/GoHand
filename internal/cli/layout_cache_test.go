package cli

import (
	"strings"
	"testing"
)

func TestDraftAndStreamReuseHistory(t *testing.T) {
	u := screenApp(t)
	u.push("user", "first")
	base := u.layout()
	u.editor.Insert("draft")
	u.frame()
	after := u.layout()
	if &base.rows[0] != &after.rows[0] || &base.runs[0] != &after.runs[0] {
		t.Fatal("draft relaid out history")
	}
	for _, word := range []string{"one", " two"} {
		u.observe("text", Item{"delta": word})
		u.frame()
	}
	if got := visibleLines(u.conversation()); strings.Count(got, "one") != 1 || !strings.Contains(got, "one two") {
		t.Fatal(got)
	}
	u.observe("retry", Item{})
	u.observe("tool_start", Item{"id": "p", "name": "parallel", "args": Item{"commands": []Item{{"command": "abc"}, {"command": "def"}}}})
	u.expanded = true
	u.frame()
	u.observe("parallel_progress", Item{"id": "p", "results": []Item{{"result": "progress\n[exit 0, 0.1s]"}, nil}})
	if got := visibleLines(u.conversation()); !strings.Contains(got, "progress") || strings.Contains(got, "one two") {
		t.Fatal(got)
	}
}
