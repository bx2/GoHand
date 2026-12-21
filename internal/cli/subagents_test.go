package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSubagentActivity(t *testing.T) {
	u := screenApp(t)
	u.observe("tool_start", Item{"name": "wait_agent", "id": "call"})
	u.started = time.Now()
	view := func() string { return visibleLines(u.progress(time.Now())) }
	for i := range 4 {
		u.observe("agent_progress", Item{"status": "running", "id": fmt.Sprint(i), "activity": "Thinking", "task": "Implement feature\ncheck output"})
	}
	u.observe("agent_progress", Item{"status": "running", "id": "1", "activity": "parallel", "task": "Run tests", "usage": Item{"input_tokens": 79, "output_tokens": 9}})
	got := view()
	if !strings.Contains(got, "Agent 1 · parallel · 88 tokens · Run tests") || !strings.Contains(got, "+1 more running") || !strings.Contains(got, "Implement feature check output") || u.activity != "Waiting for agents" || len(u.log) != 1 {
		t.Fatal(got)
	}
	u.observe("agent_progress", Item{"id": "1", "status": "done"})
	if got := view(); strings.Contains(got, "Agent 1") || !strings.Contains(got, "Agent 3") || strings.Contains(got, "more running") {
		t.Fatal(got)
	}
}
