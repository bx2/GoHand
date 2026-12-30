package cli

import (
	"strings"
	"testing"
	"time"

	"gohand/internal/session"
)

func TestLiveProgressClicks(t *testing.T) {
	u, _ := mouseApp(t)
	u.cancel = func() {}
	u.started, u.phase = time.Now(), time.Now()
	u.activity, u.running = "Running", "make check"
	u.queued = []queuedMessage{{Draft: "keep queued"}}
	u.observe("job_start", Item{"job_id": "abc", "name": "bash"})
	u.s.State.Reminders = []session.Reminder{{Message: "phone home"}}
	check := func(jobs, tool bool) {
		t.Helper()
		u.rows, _, _ = u.frame()
		u.refreshActivity(u.started.Add(time.Second))
		got := visibleLines(u.rows)
		if u.jobsRow < 0 || u.jobsRow+1+u.jobView.height != u.reminderView.row ||
			u.reminderView.row+1+u.reminderView.height != u.activityRow ||
			(u.jobView.height > 0) != jobs || strings.Contains(got, "○ Background jobs") != jobs ||
			strings.Contains(got, "○ Running…") != tool || strings.Contains(got, "make check") != tool ||
			!strings.Contains(got, "keep queued") {
			t.Fatal(got)
		}
	}
	click := func(row int) { mouseAt(u, "down", 4, row); mouseAt(u, "up", 4, row) }
	check(false, false)
	for _, d := range []*disclosure{&u.jobView, &u.toolView} {
		mouseAt(u, "down", 4, d.row)
		mouseAt(u, "move", 5, d.row)
		mouseAt(u, "up", 4, d.row)
		mouseAt(u, "down", d.width, d.row)
		mouseAt(u, "up", d.width, d.row)
	}
	check(false, false)
	click(u.jobsRow)
	check(true, false)
	click(u.activityRow)
	check(true, true)
	u.key("\x0f")
	check(true, true)
	click(u.jobsRow)
	check(false, true)
	click(u.activityRow)
	check(false, false)
	u.key("\x0f")
	check(false, false)
}

func TestLiveProgressResize(t *testing.T) {
	u, _ := mouseApp(t)
	u.cancel = func() {}
	u.activity, u.running, u.tail = "Running", "make check", "first\nlast"
	u.queued = []queuedMessage{{Draft: "keep queued"}}
	u.observe("job_start", Item{"job_id": "abc", "name": "bash"})
	u.observe("agent_progress", Item{"id": "one", "status": "running", "task": "Check files"})
	u.s.State.Reminders = []session.Reminder{{Message: "phone home"}}
	u.key("\x0f")
	for _, h := range []int{32, 10, 9, 8, 32} {
		u.screen.Height = h
		u.rows, _, _ = u.frame()
		u.refreshActivity(time.Now())
		got := visibleLines(u.rows)
		if strings.Contains(got, "keep queued") != (h >= 10) || !strings.Contains(got, "Running…") ||
			!strings.Contains(got, "Background agents") || !strings.Contains(got, "Background jobs") ||
			strings.Contains(got, "Scheduled reminders") != (h >= 9) ||
			strings.Contains(got, "Check files") != (h == 32) || strings.Contains(got, "make check") != (h == 32) {
			t.Fatalf("height %d:\n%s", h, got)
		}
		if h == 10 && (u.jobsRow != 0 || u.agentView.row != 1 || u.reminderView.row != 2 || u.activityRow != 3) {
			t.Fatal(got)
		}
	}
}

func TestBackgroundRunsJoinHistory(t *testing.T) {
	for _, early := range []bool{false, true} {
		u := screenApp(t)
		u.cancel = func() {}
		u.expanded = true
		call := Item{"id": "call", "name": "bash", "args": Item{"command": "make"}}
		event := Item{"job_id": "abc", "agent_id": "root"}
		done := event.With(Item{"result": "broken\n[exit 2, 0.1s]"})
		u.observe("tool_start", call)
		if early {
			u.observe("job_end", done)
		}
		u.observe("job_start", event)
		u.observe("tool_end", event.With(Item{"id": "call", "result": "Running job abc"}))
		if !early {
			if got := visibleLines(u.conversation()); got != "" {
				t.Fatal(got)
			}
			if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "job abc · $ make") {
				t.Fatal(got)
			}
		}
		u.observe("tool_start", Item{"id": "next", "name": "bash", "args": Item{"command": "pwd"}})
		u.observe("tool_end", Item{"id": "next", "result": "dir\n[exit 0, 0.2s]"})
		if !early {
			if got := visibleLines(u.conversation()); strings.Contains(got, "make") || !strings.Contains(got, "Ran 1 shell command") {
				t.Fatal(got)
			}
			u.observe("job_end", done)
		}
		if got := visibleLines(u.conversation()); len(u.jobData) != 0 || len(u.jobs) != 0 || !strings.Contains(got, "Ran 2 shell commands · 1 failed") || strings.Count(got, "broken") != 1 || strings.Index(got, "make") > strings.Index(got, "pwd") {
			t.Fatal(got)
		}
	}
}

func TestHandoffWithoutToolEnd(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": "make"}})
	job := Item{"job_id": "abc", "agent_id": "root"}
	u.observe("job_start", job)
	u.resetStreams() // interruption can skip the foreground tool_end
	if got := visibleLines(u.conversation()); got != "" {
		t.Fatal(got)
	}
	u.workerEvents = []event{{kind: "job_end", data: job.With(Item{"result": "cancelled\n[exit 1, 0.1s]"})}}
	u.flushWorkers()
	u.resetWorkers()
	if got := visibleLines(u.conversation()); !strings.Contains(got, "cancelled") || strings.Count(got, "make") != 1 {
		t.Fatal(got)
	}
}

func TestQueuedRowsKeepActiveHeader(t *testing.T) {
	u := screenApp(t)
	u.screen.Height = 8
	u.cancel = func() {}
	u.started = time.Now()
	u.observe("tool_start", Item{"name": "wait_event"})
	u.queued = []queuedMessage{{Draft: "one"}, {Draft: "two"}, {Draft: "three"}}
	rows, _, _ := u.frame()
	if u.activityRow < 0 || !strings.Contains(visibleLines(rows), "Waiting for input") || len(u.queued) != 3 {
		t.Fatal(visibleLines(rows))
	}
	if got := visibleLines(u.conversation()); got != "" {
		t.Fatal(got)
	}
}

func TestReopenBackgroundGroup(t *testing.T) {
	u := screenApp(t)
	s := session.Session{Path: t.TempDir()}
	for _, e := range []Item{
		{"type": "tool_call", "id": "cmd", "name": "bash", "args": Item{"command": "make"}},
		{"type": "tool_result", "id": "cmd", "job_id": "abc", "result": "Running job abc"},
		{"type": "tool_call", "id": "batch", "name": "parallel", "args": Item{"commands": []Item{{"command": "go test"}, {"command": "pwd"}}}},
		{"type": "tool_result", "id": "batch", "job_id": "xyz", "result": "Running job xyz"},
		{"type": "job_result", "id": "batch", "job_id": "xyz", "result": "combined", "results": []Item{{"result": "pass\n[exit 0, 0.2s]"}, {"result": "dir\n[exit 0, 0.1s]"}}},
		{"type": "job_result", "id": "cmd", "job_id": "abc", "result": "broken\n[exit 2, 0.1s]"},
	} {
		if err := s.Append(e.String("type"), e); err != nil {
			t.Fatal(err)
		}
	}
	u.s = s
	u.reloadHistory()
	u.expanded = true
	got := visibleLines(u.conversation())
	if !strings.Contains(got, "Ran 3 shell commands · 1 failed") || strings.Count(got, "broken") != 1 || !strings.Contains(got, "pass") || strings.Contains(got, "background") || strings.Index(got, "make") > strings.Index(got, "go test") {
		t.Fatal(got)
	}
}

func TestClippedLiveOutput(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.jobs = []string{"abc"}
	u.job("abc").tail = "oldest\nolder\nlatest"
	now := time.Now()
	rows := u.progress(now)
	if got := visibleLines(u.trimProgress(rows, 0, 2, now)); !strings.Contains(got, "job abc") || !strings.Contains(got, "latest") || strings.Contains(got, "old") {
		t.Fatal(got)
	}
	u.jobs = nil
	u.cancel = func() {}
	u.started = now
	u.observe("tool_start", Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "make"}, {"command": "pwd"}, {"command": "ls"}}}})
	done := Item{"result": "ok\n[exit 0, 0.1s]"}
	u.observe("parallel_progress", Item{"id": "batch", "done": 2, "results": []Item{nil, done, done}})
	rows = u.progress(now)
	if got := visibleLines(u.trimProgress(rows, 0, 2, now)); !strings.Contains(got, "$ make · running") || strings.Contains(got, "exit 0") {
		t.Fatal(got)
	}
}
