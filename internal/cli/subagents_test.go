package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestSubagentActivity(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.observe("tool_start", Item{"name": "wait_agent", "id": "call"})
	u.started = time.Now()
	view := func() string { return visibleLines(u.progress(time.Now())) }
	for i := range 4 {
		u.observe("agent_progress", Item{"status": "running", "id": fmt.Sprint(i), "activity": "Thinking", "task": "Implement feature\ncheck output"})
	}
	u.observe("agent_progress", Item{"status": "running", "id": "1", "activity": "parallel", "task": "Run tests", "usage": Item{"input_tokens": 79, "output_tokens": 9}})
	got := view()
	if !strings.Contains(got, "Run tests · parallel · 88 tokens · Agent 1") || !strings.Contains(got, "+1 more running") || !strings.Contains(got, "Implement feature check output") || u.activity != "Waiting for agents" || len(u.log) != 1 {
		t.Fatal(got)
	}
	u.observe("agent_progress", Item{"id": "1", "status": "done"})
	if got := view(); strings.Contains(got, "Agent 1") || !strings.Contains(got, "Agent 3") || strings.Contains(got, "more running") {
		t.Fatal(got)
	}
}

func TestWorkerViewCache(t *testing.T) {
	u := screenApp(t)
	s := session.Session{Path: t.TempDir()}
	add := func(kind string, e Item) {
		t.Helper()
		if err := s.Append(kind, e); err != nil {
			t.Fatal(err)
		}
	}
	frame := func() string {
		rows, _, _ := u.frame()
		return visibleLines(rows)
	}
	add("user", Item{"text": "shared", "context_only": true})
	add("user", Item{"text": "first"})
	add("assistant", Item{"text": "**original** reply"})
	v := &workerView{id: "selected", path: s.Path, input: termui.Panel{Prompt: true, WrapInput: true}}
	u.view = v
	v.refresh("running")
	if got := frame(); !strings.Contains(got, "shared") || !strings.Contains(got, "original reply") {
		t.Fatal(got)
	}
	rows, reply := &v.rows[0], &v.markdown.replies[2].rows[0]
	add("model_call", Item{"model": "worker"})
	u.observe("agent_progress", Item{"id": v.id, "status": "done"})
	u.workerKey(termui.Paste + "draft")
	if got := frame(); !strings.Contains(got, "draft") || !strings.Contains(got, "done") || &v.rows[0] != rows {
		t.Fatal("draft/status update rebuilt the worker history", got)
	}
	add("tool_call", Item{"name": "spawn_agent", "args": Item{"task": "nested"}})
	u.observe("agent_progress", Item{"id": "other", "status": "running"})
	if got := frame(); strings.Contains(got, "nested") || v.status != "done" {
		t.Fatal("unrelated progress refreshed the open worker", got)
	}
	u.workerEvents = []event{{kind: "agent_progress", data: Item{"id": v.id, "status": "running"}}}
	u.flushWorkers()
	if got := frame(); !strings.Contains(got, "spawn_agent") || &v.markdown.replies[2].rows[0] != reply {
		t.Fatal("late append lost the cached reply or folded an agent call", got)
	}
	add("rewind", Item{"users": 0})
	add("user", Item{"text": "second"})
	add("assistant", Item{"text": "replacement"})
	add("finish", Item{"outcome": "replied"})
	v.refresh("done")
	if got := frame(); !strings.Contains(got, "replacement") || strings.Contains(got, "original") || !strings.Contains(got, "shared") {
		t.Fatal("same-length rewind left stale rows", got)
	}
	defer palette(false)
	for _, change := range []func(){
		func() { u.screen.Width /= 2 }, func() { u.screen.Height-- },
		func() { u.c.Dir = t.TempDir() }, func() { palette(true) },
	} {
		before := &v.rows[0]
		change()
		if got := frame(); !strings.Contains(got, "replacement") || &v.rows[0] == before {
			t.Fatal("screen, directory or palette change reused stale layout", got)
		}
	}
}

func TestWorkerLayoutPrefix(t *testing.T) {
	u := screenApp(t)
	v := &workerView{input: termui.Panel{Prompt: true}}
	u.view = v
	call := func(id string) Item {
		return Item{"type": "tool_call", "id": id, "name": "bash", "args": Item{"command": "cat " + id}}
	}
	result := func(id string) Item {
		return Item{"type": "tool_result", "id": id, "name": "bash", "result": "missing " + id + "\n[exit 1, 0.1s]"}
	}
	for i, e := range []Item{
		{"type": "user", "text": "first"},
		{"type": "assistant", "text": "one"}, {"type": "assistant", "text": "two"},
		call("a"), result("a"), call("b"), call("c"),
		{"type": "notice", "text": "interleaved"}, result("c"), result("b"),
		{"type": "tool_call", "name": "session_search", "id": "search"},
		{"type": "tool_result", "id": "search", "result": "found"},
		call("pending"), {"type": "interrupt"}, result("pending"),
		{"type": "user", "text": "next", "timestamp": "2026-01-01T10:00:00Z"},
		{"type": "assistant", "text": "**new** reply"}, {"type": "notice", "text": "done"},
		{"type": "finish", "outcome": "replied", "timestamp": "2026-01-01T10:00:13Z"},
	} {
		v.log = append(v.log, e)
		u.frame()
		fresh := &app{log: v.log}
		fresh.screen.Width, fresh.screen.Height = u.screen.Width, u.screen.Height
		if want := fresh.layoutFrom(false, &workerPrefix{}).rows; !slices.Equal(v.rows, want) {
			t.Fatalf("after event %d: got %q, want %q", i, v.rows, want)
		}
	}
	if v.prefix.events != len(v.log)-1 {
		t.Fatal("finished commands kept invalidating earlier rows", v.prefix.events)
	}
}

func TestSubagentViewDuringIdleParent(t *testing.T) {
	var calls atomic.Int32
	active := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		calls.Add(1)
		input := obj.Compact(req["input"])
		answer := "parent reply"
		switch {
		case strings.Contains(input, "direct follow-up"):
			if !strings.Contains(input, "worker task") {
				t.Error("worker context lost")
			}
			answer = "resumed reply"
		case strings.Contains(input, "function_call_output"):
		case strings.Contains(input, "worker task"):
			close(active)
			<-r.Context().Done()
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "function_call", "call_id": "spawn", "name": "spawn_agent", "arguments": `{"task":"worker task"}`}}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": answer}}}}})
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	defer u.closeAgent()
	u.screen.Width, u.screen.Height = 90, 30
	u.submit("parent")
	event := func() {
		v := nextShellEvent(t, u)
		if v.done != nil {
			v.done()
		} else {
			u.observe(v.kind, v.data)
		}
	}
	for u.busy() || len(u.agents) == 0 {
		event()
	}
	select {
	case <-active:
	case <-time.After(5 * time.Second):
		t.Fatal("no live worker")
	}
	rows, _, _ := u.frame()
	if !strings.Contains(visibleLines(rows), "Background agents") || u.agentView.row < 0 {
		t.Fatal(visibleLines(rows))
	}
	u.editor.Set("saved parent draft")
	u.slash("/subagents", "")
	if u.panel == nil {
		t.Fatal("no picker")
	}
	u.key(termui.Enter)
	if u.view == nil {
		t.Fatal("no worker view")
	}
	u.key("\x03")
	for u.view.status != "stopped" {
		event()
	}
	u.key(termui.Paste + "direct follow-up")
	u.key(termui.Enter)
	for u.view.status != "done" {
		event()
	}
	rows, _, _ = u.frame()
	if !strings.Contains(visibleLines(rows), "resumed reply") {
		t.Fatal(visibleLines(rows))
	}
	u.key(termui.Esc)
	if u.view != nil || u.busy() || u.editor.Text != "saved parent draft" || calls.Load() != 4 || u.s.State.Calls != 3 || len(u.s.Prompts()) != 1 {
		t.Fatal(u.editor.Text, calls.Load(), u.s.State)
	}
}

func TestActorModeAndJobReceipts(t *testing.T) {
	configured := Item{"actors": 3, "private_lines": true}
	for _, tc := range []struct {
		args     []string
		settings Item
		actors   int
		private  bool
	}{
		{nil, nil, 0, false},
		{nil, configured, 3, true},
		{[]string{"--private-lines"}, nil, 0, true},
		{[]string{"--actors", "0", "-p", "task"}, configured, 0, true},
		{[]string{"--resume", "id", "--private-lines=false"}, configured, 3, false},
	} {
		o, err := parse(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		o.settings = tc.settings
		if n, private := o.subagentSettings(); n != tc.actors || private != tc.private {
			t.Fatalf("%v: got %d, %t", tc.args, n, private)
		}
	}
	for _, n := range []int{-1, 0, 3, 65} {
		o, err := parse([]string{"--actors", fmt.Sprint(n), "-p", "test"})
		if n < 0 || n > 64 {
			if err == nil {
				t.Fatal("accepted invalid standby count", n)
			}
			continue
		}
		if err != nil || o.actors == nil || *o.actors != n || o.task != "test" {
			t.Fatal(o.actors, o.task, err)
		}
	}
	for _, tool := range []string{"bash", "parallel"} {
		u := screenApp(t)
		u.screen.Width, u.screen.Height = 95, 30
		u.editor.Set("pending draft")
		cmd := Item{"command": "echo running"}
		args := cmd
		if tool == "parallel" {
			args = Item{"commands": []Item{cmd, cmd}}
		}
		call := Item{"id": "call", "name": tool, "args": args}
		event := Item{"job_id": "abc123", "agent_id": "root"}
		u.observe("tool_start", call)
		u.observe("job_start", event)
		u.observe("tool_end", call.With(Item{"job_id": "abc123", "result": "Running job abc123"}))
		for _, expanded := range []bool{false, true} {
			u.expanded = expanded
			rows, _, _ := u.frame()
			view := visibleLines(rows)
			if !strings.Contains(view, "Background jobs") || strings.Contains(view, "job abc123") != expanded || strings.Contains(view, "not run") || strings.Contains(view, "failed") || strings.Contains(view, "echo running") != expanded {
				t.Fatal(view)
			}
		}
		u.observe("job_end", event)
		rows, _, _ := u.frame()
		if strings.Contains(visibleLines(rows), "Background jobs") || u.editor.Text != "pending draft" {
			t.Fatal(visibleLines(rows))
		}
	}
}

func TestWorkerJobFinishesAfterTurn(t *testing.T) {
	u := screenApp(t)
	s := session.Session{Path: t.TempDir()}
	v := &workerView{id: "worker", path: s.Path, input: termui.Panel{Prompt: true, WrapInput: true}}
	u.view = v
	if err := s.Append("tool_call", Item{"id": "cmd", "name": "bash", "args": Item{"command": "make"}}); err != nil {
		t.Fatal(err)
	}
	job := Item{"id": "cmd", "job_id": "abc", "agent_id": v.id}
	u.observe("job_start", job)
	if err := s.Append("tool_result", job.With(Item{"result": "Running job abc"})); err != nil {
		t.Fatal(err)
	}
	v.refresh("done")
	u.frame()
	if err := s.Append("job_result", job.With(Item{"result": "broken\n[exit 2, 0.1s]"})); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`[job] {"id":"abc","result":"broken\n[exit 2, 0.1s]"}`, `[job] {"id":"older","result":"legacy"}`} {
		if err := s.Append("user", Item{"text": text, "context_only": true}); err != nil {
			t.Fatal(err)
		}
	}
	u.observe("job_end", job)
	rows, _, _ := u.frame()
	if got := visibleLines(rows); v.status != "done" || strings.Count(got, "broken") != 1 || !strings.Contains(got, "legacy") || strings.Contains(got, "Sent to background") {
		t.Fatal(got)
	}
}
