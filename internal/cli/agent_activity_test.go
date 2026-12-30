package cli

import (
	"strings"
	"testing"
	"time"
)

func TestGroupedAgentActivity(t *testing.T) {
	u := screenApp(t)
	u.cancel = func() {}
	show := func() string { return visibleLines(u.conversation()) }
	for _, id := range []string{"a", "b", "c", "d"} {
		call := Item{"id": id, "name": "spawn_agent", "args": Item{"task": "review " + id}}
		u.observe("tool_start", call)
		u.observe("tool_end", call.With(Item{"result": `{"id":"` + id + `","status":"started"}`}))
	}
	const launches = " ├─● Spawned 4 agents"
	if got := show(); got != launches {
		t.Fatal(got)
	}
	wait := Item{"name": "wait_event", "id": "w", "args": Item{"timeout_s": 30}}
	u.observe("tool_start", wait)
	if got := show(); got != launches {
		t.Fatal(got)
	}
	if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "Waiting for input") || strings.Contains(got, "wait_event(") {
		t.Fatal(got)
	}
	u.observe("tool_end", wait.With(Item{"result": "input available"}))
	u.log = append(u.log, Item{"type": "user", "context_only": true}, Item{"type": "reasoning", "text": "internal"})
	u.observe("tool_start", wait)
	u.observe("tool_end", wait.With(Item{"result": "timed out"}))
	const folded = launches + "\n\n ├─● Waited for input ×2"
	if got := show(); got != folded {
		t.Fatal(got)
	}
	u.expanded = true
	full := show()
	for _, want := range []string{"review a", "started", "review b", "review c", "review d", "wait_event(", "input available", "wait_event(", "timed out"} {
		_, tail, ok := strings.Cut(full, want)
		if !ok {
			t.Fatalf("missing %q: %s", want, full)
		}
		full = tail
	}
	u.expanded = false
	if got := show(); got != folded {
		t.Fatal(got)
	}
}

func TestAgentGroupBoundaries(t *testing.T) {
	u := screenApp(t)
	wait := Item{"name": "wait_agent", "id": "w"}
	done := wait.With(Item{"result": `[{"id":"a","status":"done"}]`})
	u.observe("tool_start", wait)
	u.say("Agent a finished")
	u.observe("tool_end", done)
	u.observe("tool_start", wait)
	u.observe("tool_end", done)
	u.observe("tool_start", wait)
	u.observe("tool_end", wait.With(Item{"result": `[{"status":"error","id":"b"}]`}))
	u.observe("tool_start", Item{"name": "spawn_agent", "id": "f"})
	u.observe("tool_end", Item{"id": "f", "result": "spawn_agent: invalid task"})
	u.observe("tool_start", wait)
	u.push("interrupt", "")
	got := visibleLines(u.conversation())
	for _, want := range []string{"Waited for agents", "Agent a finished", "Waited for agents", "wait_agent(", "error", "spawn_agent(", "invalid task", "wait_agent(", "Interrupted"} {
		_, tail, ok := strings.Cut(got, want)
		if !ok {
			t.Fatalf("missing %s: %s", want, got)
		}
		got = tail
	}
}

func TestLongAgentReports(t *testing.T) {
	u := screenApp(t)
	call := Item{"name": "wait_agent", "id": "w"}
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": `[{"id":"a","result":"` + strings.Repeat("long report ", 40) + `failure reason","status":"error"}]`}))
	if got := visibleLines(u.conversation()); !strings.Contains(got, "Agent failed or stopped") {
		t.Fatal(got)
	}
	u.expanded = true
	for _, tail := range []string{"first", "second"} {
		u.tail = tail
		if got := visibleLines(u.conversation()); !strings.Contains(got, "failure") || !strings.Contains(got, "reason") || len(u.outputs.agents) != 2 {
			t.Fatal(got)
		}
	}
	u.expanded = false
	u.layout()
	if len(u.outputs.agents) != 0 {
		t.Fatal("kept expanded history")
	}
}

func TestWorkerKeepsAgentTrace(t *testing.T) {
	u := screenApp(t)
	call := Item{"id": "w", "name": "wait_event"}
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": "input available"}))
	if got := visibleLines(u.layoutHistory(false).rows); !strings.Contains(got, "wait_event(") || !strings.Contains(got, "input available") {
		t.Fatal(got)
	}
}

func TestStandbyWaitIsNotFailure(t *testing.T) {
	const idle = `{"id":"a","status":"idle"}`
	for reports, want := range map[string]agentOutcome{
		`[` + idle + `]`:                                        showAgentResult,
		`[{"id":"a","status":"unknown"}]`:                       showAgentResult,
		`[` + idle + `,{"id":"b","status":"stopped_max_cost"}]`: failedWait,
	} {
		if got := classifyAgentResult("wait_agent", reports).outcome; got != want {
			t.Errorf("%s: got %d, want %d", reports, got, want)
		}
	}
}

func TestNewToolsGroupByDefault(t *testing.T) {
	u := screenApp(t)
	for _, name := range []string{"future_tool", "remind_self"} {
		for _, id := range []string{"one", "two"} {
			call := Item{"name": name, "id": id, "args": Item{"key": "experiment"}}
			u.observe("tool_start", call)
			u.observe("tool_end", call.With(Item{"result": "completed"}))
		}
	}
	bad := Item{"name": "future_tool", "id": "bad"}
	u.observe("tool_start", bad)
	u.observe("tool_end", bad.With(Item{"result": "future_tool: invalid argument"}))
	got := visibleLines(u.conversation())
	if !strings.Contains(got, "future_tool ×2") || !strings.Contains(got, "Requested cancellation of 2 reminders") || !strings.Contains(got, "invalid argument") || strings.Contains(got, "completed") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := visibleLines(u.conversation()); strings.Count(got, "completed") != 4 || strings.Count(got, "experiment") != 4 {
		t.Fatal(got)
	}
}

func TestQuietCheckTrace(t *testing.T) {
	u := screenApp(t)
	u.observe("reminder_start", nil)
	for _, name := range []string{"remind_self", "end_turn_silently"} {
		call := Item{"name": name, "id": name}
		u.observe("tool_start", call)
		u.observe("tool_end", call.With(Item{"result": "completed"}))
	}
	u.observe("finish", Item{"outcome": "silent"})
	u.push("assistant", "later reply")
	if got := visibleLines(u.conversation()); strings.Contains(got, "remind_self") || strings.Contains(got, "end_turn") || !strings.Contains(got, "later reply") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := visibleLines(u.conversation()); !strings.Contains(got, "remind_self") || !strings.Contains(got, "end_turn") {
		t.Fatal(got)
	}
}

func TestLiveReminderTrace(t *testing.T) {
	u := screenApp(t)
	u.cancel = func() {}
	u.opts.settings = Item{"thinking": "full"}
	u.observe("reminder_start", nil)
	u.observe("retry", Item{"reason": "private retry"})
	u.observe("reasoning", Item{"delta": "**private reasoning**"})
	u.running = "private command"
	u.tail = "private output"
	u.preview = Item{"descriptions": []string{"private preview"}}
	show := func() string { return visibleLines(u.conversation()) + visibleLines(u.progress(time.Now())) }
	if got := show(); strings.Contains(got, "private") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := show(); !strings.Contains(got, "private reasoning") || !strings.Contains(got, "private retry") {
		t.Fatal(got)
	}
}

func TestAgentReportTree(t *testing.T) {
	u, _ := mouseApp(t)
	call := Item{"name": "wait_agent", "id": "w", "args": Item{}}
	u.observe("tool_start", call)
	u.observe("agent_progress", Item{"id": "a", "status": "done", "task": "review A", "usage": Item{"input_tokens": 20, "output_tokens": 3}})
	u.observe("tool_end", call.With(Item{"result": `[{"id":"a","status":"done","task":"review A","usage":{"input_tokens":20,"output_tokens":3},"result":"approved A"},{"id":"b","status":"done","task":"review B","result":"approved B"}]`}))
	u.observe("agent_progress", Item{"id": "b", "status": "done", "task": "review B"})
	u.observe("agent_progress", Item{"id": "other", "status": "done", "task": "unrelated"})
	frame := func() string { u.frame(); return visibleLines(u.conversation()) }
	click := func(x, y int) string { mouseAt(u, "down", x, y); mouseAt(u, "up", x, y); return frame() }
	folded := frame()
	if !strings.HasPrefix(folded, " ├─● Waited for agents") || strings.Contains(folded, "review") || !strings.Contains(folded, "├─● Agent other · done") || strings.Contains(folded, "unrelated") {
		t.Fatal(folded)
	}
	if got := click(3, 0); !strings.HasPrefix(got, ` ├─○ Waited for agents
 │ ├─● Agent a · done · 23 tokens
 │ ╰─● Agent b · done`) || strings.Contains(got, "approved") {
		t.Fatal(got)
	}
	opened := click(5, 2)
	if !strings.Contains(opened, "Task: review B") || !strings.Contains(opened, "Result: approved B") || strings.Contains(opened, "review A") || strings.Count(opened, "review B") != 1 {
		t.Fatal(opened)
	}
	if click(3, 0) != folded || click(3, 0) != opened {
		t.Fatal("lost agent tree state")
	}
	u.key("\x0f")
	if got := frame(); strings.Count(got, "approved") != 2 || strings.Count(got, "review A") != 1 || !strings.Contains(got, "wait_agent(") {
		t.Fatal(got)
	}
	u.key("\x0f")
	if got := frame(); got != folded {
		t.Fatal(got)
	}
}

func TestMessageToolTree(t *testing.T) {
	u, _ := mouseApp(t)
	for _, id := range []string{"a", "b"} {
		call := Item{"id": id, "name": "send_message", "args": Item{"id": id, "message": "check"}}
		u.observe("tool_start", call)
		u.observe("tool_end", call.With(Item{"result": "Resumed " + id}))
	}
	u.frame()
	for _, p := range []cell{{0, 3}, {1, 5}} {
		mouseAt(u, "down", p.col, p.row)
		mouseAt(u, "up", p.col, p.row)
		u.frame()
	}
	got := visibleLines(u.conversation())
	if !strings.Contains(got, "├─○ Sent 2 messages") || !strings.Contains(got, "├─○ send_message(") || !strings.Contains(got, "╰─● send_message(") || !strings.Contains(got, "Resumed a") || strings.Contains(got, "Resumed b") {
		t.Fatal(got)
	}
}

func TestWaitMatchesOneExactCompletion(t *testing.T) {
	u := screenApp(t)
	call := Item{"name": "wait_agent", "id": "wait"}
	u.observe("tool_start", call)
	for _, tokens := range []int{99901, 99901, 99902} {
		u.observe("agent_progress", Item{"id": "a", "status": "done", "task": "same task", "usage": Item{"input_tokens": tokens}})
	}
	u.observe("tool_end", call.With(Item{"result": `[{"id":"a","status":"done","task":"same task","usage":{"input_tokens":99901}}]`}))
	links := linkCommands(u.log, make(map[agentBlock]agentResult), nil)
	if len(links.hidden) != 1 || links.hidden[3] {
		t.Fatalf("wrong completions hidden: %v", links.hidden)
	}
	if got := visibleLines(u.conversation()); strings.Count(got, "├─● Agent a · done") != 2 {
		t.Fatal(got)
	}
}

func TestStandaloneAgentCompletion(t *testing.T) {
	u, _ := mouseApp(t)
	u.observe("agent_progress", Item{"id": "a", "status": "done", "task": "Check files\nReport results", "usage": Item{"input_tokens": 6200}})
	frame := func() string { u.frame(); return visibleLines(u.conversation()) }
	folded := " ├─● Agent a · done · 6.2K tokens"
	opened := " ├─○ Agent a · done · 6.2K tokens\n │  ╰─ Task: Check files\n │     Report results"
	if got := frame(); got != folded {
		t.Fatal(got)
	}
	for _, want := range []string{opened, folded} {
		mouseAt(u, "down", 3, 0)
		mouseAt(u, "up", 3, 0)
		if got := frame(); got != want {
			t.Fatal(got)
		}
	}
	u.key("\x0f")
	if got := frame(); got != opened {
		t.Fatal(got)
	}
	u.key("\x0f")
	frame()
	mouseAt(u, "down", 3, 0)
	mouseAt(u, "up", 3, 0)
	if got := frame(); got != opened || u.outputs.blocks != nil {
		t.Fatal("standalone notice should not retain tool output", got)
	}
	call := Item{"name": "wait_agent", "id": "w"}
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": `[{"id":"a","status":"done","task":"Check files\nReport results","usage":{"input_tokens":6200},"result":"ok"}]`}))
	if got := frame(); got != " ├─● Waited for agents" || u.outputs.blocks != nil {
		t.Fatal(got)
	}
}

func TestToolGroupLabels(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         Item
		active, done string
	}{
		{"list_agents", Item{}, "Listing agents", "Listed agents"},
		{"send_message", Item{}, "Sending a message", "Sent a message"},
		{"stop_agent", Item{}, "Asking an agent to stop", "Asked an agent to stop"},
		{"ask_agent", Item{}, "Asking a question", "Asked a question"},
		{"session_search", Item{}, "Searching session history", "Searched session history"},
		{"cancel_job", Item{}, "Requesting cancellation of a background job", "Requested cancellation of a background job"},
		{"remind_self", Item{"key": "test", "after_s": 10, "message": "check"}, "Scheduling a reminder", "Scheduled a reminder"},
		{"remind_self", Item{"key": "test"}, "Requesting cancellation of a reminder", "Requested cancellation of a reminder"},
		{"end_turn_silently", Item{}, "Ending turn silently", "Ended turn silently"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := screenApp(t)
			u.cancel = func() {}
			call := Item{"name": tc.name, "id": "a", "args": tc.args}
			u.observe("tool_start", call)
			if got := visibleLines(u.conversation()); got != "" {
				t.Fatal(got)
			}
			if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "Running") || strings.Contains(got, tc.name+"(") {
				t.Fatal(got)
			}
			u.expanded = true
			if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, tc.name+"(") {
				t.Fatal(got)
			}
			u.expanded = false
			cancellations := 0
			if tc.name == "remind_self" && len(tc.args) == 1 {
				cancellations = 1
			}
			if got := toolGroupLabel(tc.name, 1, cancellations, true); got != tc.active {
				t.Fatal(got)
			}
			u.observe("tool_end", call.With(Item{"result": "ok"}))
			if got := visibleLines(u.conversation()); got != " ├─● "+tc.done {
				t.Fatal(got)
			}
			u.key("\x0f")
			if got := visibleLines(u.conversation()); !strings.Contains(got, tc.name+"(") {
				t.Fatal(got)
			}
		})
	}
}

func TestCompletionAcrossTurns(t *testing.T) {
	for _, silent := range []bool{false, true} {
		u := screenApp(t)
		u.push("receipt", "Done")
		u.observe("agent_progress", Item{"id": "a", "status": "done", "task": "review"})
		if silent {
			u.observe("reminder_start", nil)
		} else {
			u.push("user", "Wait for the agent")
		}
		call := Item{"name": "wait_agent", "id": "w"}
		u.observe("tool_start", call)
		u.observe("tool_end", call.With(Item{"result": `[{"id":"a","status":"done","task":"review","result":"approved"}]`}))
		if silent {
			u.observe("finish", Item{"outcome": "silent"})
		}
		got := visibleLines(u.conversation())
		if strings.Contains(got, "Agent a · done") != silent || strings.Contains(got, "Waited for agents") == silent {
			t.Errorf("silent=%v: %s", silent, got)
		}
		u.key("\x0f")
		if got := visibleLines(u.conversation()); strings.Count(got, "Agent a · done") != 1 || !strings.Contains(got, "approved") {
			t.Errorf("expanded, silent=%v: %s", silent, got)
		}
	}
}

func TestGroupingAcrossMatchedCompletion(t *testing.T) {
	for _, name := range []string{"bash", "send_message"} {
		u, _ := mouseApp(t)
		for _, id := range []string{"one", "two"} {
			call := Item{"name": name, "id": id, "args": Item{"command": "echo " + id}}
			u.observe("tool_start", call)
			if id == "one" {
				u.observe("agent_progress", Item{"id": "a", "status": "done", "task": "review"})
			}
			u.observe("tool_end", call.With(Item{"result": "ok\n[exit 0, 0.1s]"}))
		}
		call := Item{"name": "wait_agent", "id": "w"}
		u.observe("tool_start", call)
		u.observe("tool_end", call.With(Item{"result": `[{"id":"a","status":"done","task":"review"}]`}))
		if got := visibleLines(u.conversation()); strings.Count(got, "├─●") != 2 {
			t.Fatal(name, got)
		}
		// The second group was opened before the wait absorbed the notice.
		u.commandToggles = map[commandNode]bool{{call: 4}: true}
		u.layoutCache = layoutCache{}
		if got := visibleLines(u.conversation()); !strings.Contains(got, "├─○") || !strings.Contains(got, "echo two") || strings.Contains(got, "echo one") {
			t.Fatal(name, got)
		}

		u.commandToggles[commandNode{call: 1}] = true
		u.layoutCache = layoutCache{}
		u.frame()
		for row, node := range u.layoutCache.frame.commandRows {
			if node == (commandNode{call: 4}) {
				mouseAt(u, "down", 3, row)
				mouseAt(u, "up", 3, row)
				break
			}
		}
		if got := visibleLines(u.conversation()); !strings.Contains(got, "echo one") || strings.Contains(got, "echo two") || strings.Count(got, "├─●") != 2 {
			t.Fatal(name, got)
		}
	}
}
