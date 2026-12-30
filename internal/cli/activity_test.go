package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/termui"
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
	if !strings.Contains(folded, "Read 1 file, listed 1 directory, ran 1 shell command · 1 failed") || strings.Contains(folded, "cat a.txt") || strings.Contains(folded, "pytest") || strings.Contains(folded, "boom") {
		t.Fatal(folded)
	}
	u.expanded = true
	full := ansi.Strip(strings.Join(u.conversation(), "\n"))
	if !strings.Contains(full, "cat a.txt") || strings.Count(full, "older output") != 25 || !strings.Contains(full, "boom") {
		t.Fatal(full)
	}
}

func TestActivityAndFooter(t *testing.T) {
	now := time.Now()
	u := app{activity: "Running", running: "pytest -q tests", started: now.Add(-75 * time.Second), phase: now.Add(-8 * time.Second), queued: []queuedMessage{{Draft: "also look at the docs"}}}
	u.screen.Width = 60
	u.toolView.toggled = true
	got := ansi.Strip(strings.Join(u.progress(now), "\n"))
	if got != " ○ Running…  1m 15s · esc to interrupt\n │  $ pytest -q tests · 8s\n │  ↳ also look at the docs · at the next step" {
		t.Fatal(got)
	}
	u.c.Model = "gpt-6.1-sol"
	u.c.Effort = "high"
	u.efforts = []string{"low", "medium", "high", "xhigh", "max"}
	u.c.Window = 500000
	u.s.State.Context = 210000
	u.s.State.Known = true
	u.s.State.Cost = 1.23
	u.s.State.Auth = "chatgpt"
	for _, w := range []int{20, 30, 40, 60, 80, 100, 120, 160} {
		u.screen.Width = w
		line := ansi.Strip(u.footer())
		if ansi.StringWidth(line) > w || !strings.Contains(line, "42%/500k") || (w >= 60) != strings.Contains(line, "? for shortcuts") || (w >= 40) != strings.Contains(line, "$1.23") || strings.Contains(line, "━") {
			t.Errorf("%d: %s", w, line)
		}
		u.flash = "Copied 120 characters"
		if w >= 30 && !strings.Contains(u.footer(), u.flash) {
			t.Error(w, u.footer())
		}
		u.flash = ""
	}
}

func TestActivityAnimation(t *testing.T) {
	u := screenApp(t)
	u.started = time.Unix(0, 0)
	u.observe("model_call", nil)
	for _, light := range []bool{false, true} {
		palette(light)
		at := func(ms int) string {
			return u.progress(u.started.Add(time.Duration(ms) * time.Millisecond))[0]
		}
		first, later := at(0), at(650)
		if plain := ansi.Strip(first); plain != " ● Thinking…  0s · esc to interrupt" || ansi.Strip(later) != plain {
			t.Fatalf("unstable status: %q, %q", first, later)
		}
		if !strings.HasPrefix(later, activityDot[100]+" ● ") || !strings.HasPrefix(at(1950), activityDot[0]+" ● ") {
			t.Fatalf("expected the dot to pulse: %q, %q", later, at(1950))
		}
		if !strings.Contains(at(706), activityLight[100]+"T") || !strings.Contains(at(1412), activityLight[100]+"k") {
			t.Fatalf("expected a left-to-right sweep: %q, %q", at(706), at(1412))
		}
		if !strings.HasSuffix(later, dim+"  0s · esc to interrupt") {
			t.Fatalf("clock or interrupt hint shimmered: %q", later)
		}
	}
	u.observe("compaction_start", nil)
	start, later := u.progress(u.started)[0], u.progress(u.started.Add(750 * time.Millisecond))[0]
	if ansi.Strip(start) != " ● Summarizing earlier messages…  0s · esc to interrupt" || ansi.Strip(later) != ansi.Strip(start) || later == start {
		t.Fatalf("expected animated compaction: %q, %q", start, later)
	}
}

func TestActivityAnimationText(t *testing.T) {
	u := screenApp(t)
	u.started = time.Unix(0, 0)
	u.activity = "e\u0301 👩‍💻 読み込み中"
	line := u.progress(u.started.Add(800 * time.Millisecond))[0]
	if !strings.Contains(line, "e\u0301") || !strings.Contains(line, "👩‍💻") || ansi.Strip(line) != " ● "+u.activity+"…  0s · esc to interrupt" {
		t.Fatalf("split grapheme: %q", line)
	}
	t.Setenv("NO_COLOR", "1")
	palette(false)
	first := u.progress(u.started)[0]
	if first != u.progress(u.started.Add(time.Second / 2))[0] || strings.Contains(first, "[38;") || ansi.Strip(first) != ansi.Strip(line) {
		t.Fatalf("NO_COLOR must keep a static label: %q", first)
	}
}

func TestActivityRowVisibility(t *testing.T) {
	u := screenApp(t)
	u.cancel = func() {}
	u.started = time.Now()
	u.observe("model_call", nil)
	check := func(visible bool) {
		t.Helper()
		rows, _, _ := u.frame()
		i := u.activityRow
		if (i >= 0) != visible || i >= len(rows) || visible && !strings.Contains(ansi.Strip(rows[i]), " ● Thinking…") {
			t.Fatalf("activity row %d, want visible=%v:\n%s", i, visible, visibleLines(rows))
		}
	}
	check(true)
	u.screen.Height = 6 // Only the connector is clipped.
	check(true)
	u.screen.Height = 5
	check(false)
	u.screen.Height = 24
	u.ask("Enter a name", "", "", false, nil)
	check(false)
	u.panel = nil
	check(true)
	u.cancel = nil
	check(false)
}

func TestFoldedCommandHistory(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width = 100
	u.log = []Item{
		{"type": "tool_call", "name": "bash", "id": "1", "args": Item{"command": "cat file"}},
		{"type": "tool_result", "id": "1", "result": "data\n[exit 0, 0.1s]"},
		{"type": "tool_call", "name": "parallel", "id": "2", "args": Item{"commands": []Item{{"command": "ls"}, {"command": "cat file"}}}},
	}
	u.expanded = true
	u.layout()
	if len(u.commandKinds) != 2 {
		t.Fatal("expanded group did not reuse command classifications")
	}
	u.expanded = false
	for range 2 {
		body := ansi.Strip(strings.Join(u.conversation(), "\n"))
		if len(u.commandKinds) != 2 || !strings.Contains(body, "2 files") || !strings.Contains(body, "1 directory") {
			t.Fatalf("unexpected folded summary: %s", body)
		}
	}
	u.reloadHistory()
	if len(u.commandKinds) != 0 {
		t.Fatal("retained command text after history replacement")
	}
}

func TestBackgroundAnimation(t *testing.T) {
	u := screenApp(t)
	u.started = time.Unix(0, 0)
	u.jobs = []string{"abc"}
	check := func(label, suffix string) {
		t.Helper()
		u.rows, _, _ = u.frame()
		u.refreshActivity(u.started)
		before := u.rows
		if !u.refreshActivity(u.started.Add(750 * time.Millisecond)) {
			t.Fatal("no animation")
		}
		for i, line := range u.rows {
			if ansi.Strip(line) == " ● "+label+suffix {
				if !strings.HasPrefix(line, warn+" ● ") || !strings.HasPrefix(before[i], warn+" ● ") || line == before[i] || !strings.HasSuffix(line, dim+suffix) {
					t.Fatalf("expected only label to animate: %q", line)
				}
				return
			}
		}
		t.Fatal(visibleLines(u.rows))
	}
	jobs := "  1 running · can edit files"
	check("Background jobs", jobs)
	u.observe("agent_progress", Item{"id": "1", "status": "running", "activity": "Thinking"})
	check("Background agents", "  1 running · can edit files · /subagents")
	check("Background jobs", jobs)
	u.agents = nil
	u.cancel = func() {}
	u.screen.Height = 6
	u.rows, _, _ = u.frame()
	if u.activityRow != 0 || u.jobsRow >= 0 {
		t.Fatal("expected clipped background")
	}
	t.Setenv("NO_COLOR", "1")
	palette(false)
	u.cancel = nil
	u.rows, _, _ = u.frame()
	if u.refreshActivity(u.started) {
		t.Fatal("NO_COLOR should stay static")
	}
}

func TestBackgroundBeforeForeground(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.cancel = func() {}
	u.activity = "Thinking"
	u.jobs = []string{"abc"}
	u.observe("agent_progress", Item{"id": "1", "status": "running", "activity": "Reading", "task": strings.Repeat("東京", 30)})
	for _, w := range []int{8, 36, 90} {
		u.screen.Width = w
		rows := u.progress(time.Now())
		if len(rows) != 5 || u.jobsRow != 0 || u.activityRow != 4 || !strings.HasPrefix(ansi.Strip(rows[3]), " └─ 東") || ansi.StringWidth(rows[3]) > w {
			t.Fatal(visibleLines(rows))
		}
		if w == 36 && !strings.Contains(ansi.Strip(rows[3]), "… · Reading") {
			t.Fatal(visibleLines(rows))
		}
	}
}

func TestClippedAgentSummary(t *testing.T) {
	for _, busy := range []bool{false, true} {
		u := screenApp(t)
		u.expanded = true
		u.jobs = []string{"abc"}
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			u.observe("agent_progress", Item{"id": id, "status": "running", "task": "Task " + id})
		}
		if busy {
			u.cancel = func() {}
			u.activity, u.running = "Running", "make"
		}
		for h, want := range map[int]string{8: "5 agents running", 9: "+4 more running", 10: "+3 more running"} {
			u.screen.Height = h
			if busy {
				u.screen.Height += 2
			}
			rows, _, _ := u.frame()
			got := visibleLines(rows)
			if !strings.Contains(got, " └─ "+want) || strings.Contains(got, "Task a") != (h > 8) || u.jobsRow != 0 || u.agentView.row != 1 {
				t.Fatal(got)
			}
		}
	}
}

func TestPinnedBackgroundJobs(t *testing.T) {
	u := screenApp(t)
	u.cancel = func() {}
	u.started = time.Unix(0, 0)
	u.activity, u.running, u.tail = "Running", "make", "first\nlast"
	u.toolView.toggled = true
	u.observe("job_start", Item{"job_id": "abc"})
	check := func() {
		t.Helper()
		u.rows, _, _ = u.frame()
		if u.jobsRow < 0 || !strings.Contains(ansi.Strip(u.rows[u.jobsRow]), " ● Background jobs  1 running") {
			t.Fatal(visibleLines(u.rows))
		}
	}
	check()
	u.refreshActivity(u.started)
	if !strings.Contains(ansi.Strip(u.rows[u.activityRow+3]), "last") || !strings.Contains(ansi.Strip(u.rows[u.activityRow]), " ○ Running…") {
		t.Fatal(visibleLines(u.rows))
	}
	u.screen.Height = 7
	check()
	if u.jobsRow != 0 || u.activityRow != 1 {
		t.Fatal(visibleLines(u.rows))
	}
	u.cancel, u.running, u.tail = nil, "", ""
	check()
	u.observe("job_end", Item{"job_id": "abc"})
	rows, _, _ := u.frame()
	if u.jobsRow >= 0 || u.activityRow >= 0 || strings.Contains(visibleLines(rows), "Background jobs") {
		t.Fatal(visibleLines(rows))
	}
}

func TestTerminalStatus(t *testing.T) {
	u := app{opts: options{dir: "/work/project"}}
	now := time.Unix(0, 0)
	check := func(title, state, kind string) {
		t.Helper()
		if a, b, c := u.terminalStatus(now); a != title || b != state || c != kind {
			t.Fatalf("got %q %q %q, want %q %q %q", a, b, c, title, state, kind)
		}
		u.screen.NativeStatus = true
		clean := "𝓖 " + strings.SplitN(title, " ", 3)[2]
		if a, b, c := u.terminalStatus(now); a != clean || b != state || c != kind {
			t.Fatalf("native: got %q %q %q, want %q %q %q", a, b, c, clean, state, kind)
		}
		u.screen.NativeStatus = false
	}
	check("𝓖 > project", "idle", "")
	u.s.ID, u.s.Title = "current", "Review"
	u.cancel = func() {}
	check("𝓖 ● Review", "working", "")
	now = now.Add(1300 * time.Millisecond)
	check("𝓖 ○ Review", "working", "")
	u.activity = "Waiting for ChatGPT"
	check("𝓖 ! Review", "blocked", "auth")
	u.panel = &termui.Panel{}
	check("𝓖 ! Review", "blocked", "question")
	u.cancel, u.panel = nil, nil
	u.jobs = []string{"job"}
	u.outcome = "done"
	check("𝓖 ○ Review", "working", "")
	u.jobs = nil
	check("𝓖 > Review", "done", "")
	u.titling, u.generatedTitle = "old", "Generated"
	check("𝓖 > Review", "done", "")
	u.titling = u.s.ID
	check("𝓖 > Generated", "done", "")
	u.s.Title, u.s.Named = "Renamed", true
	u.outcome = "error"
	u.screen.Mouse = true
	u.handleKeys([]string{termui.FocusOut, "\x1b[<35;1;1M", termui.FocusIn})
	check("𝓖 > Renamed", "error", "")
	u.key("x")
	check("𝓖 > Renamed", "idle", "")
}

func TestClickCommandSummary(t *testing.T) {
	u, _ := mouseApp(t)
	for _, id := range []string{"first", "second"} {
		u.observe("tool_start", Item{"name": "bash", "id": id, "args": Item{"command": "echo " + id}})
		u.observe("tool_end", Item{"id": id, "result": id + " output\n[exit 0, 0.1s]"})
		u.say("between")
	}
	click := func(x, y int) { mouseAt(u, "down", x, y); mouseAt(u, "up", x, y) }
	check := func(group, first, second bool) {
		t.Helper()
		rows, _, _ := u.frame()
		got := visibleLines(rows)
		if strings.Contains(got, "$ echo first") != group || strings.Contains(got, "first output") != first || strings.Contains(got, "second output") != second {
			t.Fatal(got)
		}
	}
	check(false, false, false)
	mouseAt(u, "down", 7, 0)
	mouseAt(u, "move", 9, 0)
	mouseAt(u, "up", 7, 0)
	check(false, false, false)
	click(3, 0)
	check(true, false, false)
	click(5, 1)
	check(true, true, false)
	click(7, 0)
	check(false, false, false)
	if len(u.outputs.blocks) != 0 {
		t.Fatal("hidden child kept output cached")
	}
	click(7, 0)
	check(true, true, false)
	u.key("\x0f")
	check(true, true, true)
	click(11, 1)
	check(true, false, true)
	u.key("\x0f")
	check(false, false, false)
	click(7, 0)
	check(true, false, false)
	u.key("\x0f")
	u.key("\x0f") // both keys before the next paint
	check(false, false, false)
}

func TestClickScrolledCommandSummary(t *testing.T) {
	u, _ := mouseApp(t)
	u.screen.Height = 16
	u.say(strings.Repeat("before\n", 25))
	u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": "echo long"}})
	u.observe("tool_end", Item{"id": "cmd", "result": strings.Repeat("output\n", 40) + "[exit 0, 0.1s]"})
	u.say("after")
	rows, _, _ := u.frame()
	for y, row := range rows {
		if strings.Contains(ansi.Strip(row), "Ran 1 shell command") {
			mouseAt(u, "down", 6, y)
			mouseAt(u, "up", 6, y)
			rows, _, _ = u.frame()
			if got := visibleLines(rows); !strings.Contains(got, "Ran 1 shell command") || !strings.Contains(got, "echo long") {
				t.Fatal(got)
			}
			return
		}
	}
	t.Fatal(visibleLines(rows))
}

func TestClickRunningSummary(t *testing.T) {
	u, _ := mouseApp(t)
	u.cancel = func() {}
	u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": "make"}})
	check := func(command, tail string, open bool) {
		t.Helper()
		u.tail = tail
		rows, _, _ := u.frame()
		if u.activityRow < 0 {
			t.Fatal("missing activity row")
		}
		body, progress := visibleLines(u.conversation()), visibleLines(rows[u.activityRow:])
		if strings.Contains(body, tail) || strings.Contains(body, command) || strings.Contains(progress, tail) != open || strings.Contains(progress, command) != open {
			t.Fatalf("body %q, progress %q", body, progress)
		}
	}
	check("$ make", "building", false)
	mouseAt(u, "down", 6, 0)
	mouseAt(u, "up", 6, 0)
	check("$ make", "building", false)
	mouseAt(u, "down", 6, u.activityRow)
	mouseAt(u, "up", 6, u.activityRow)
	check("$ make", "building", true)
	check("$ make", "linking", true)
	u.observe("tool_end", Item{"id": "cmd", "result": "done\n[exit 0, 0.1s]"})
	u.say("next")
	u.observe("tool_start", Item{"name": "bash", "id": "other", "args": Item{"command": "test"}})
	check("$ test", "checking", false)
}

func TestParallelCommandTree(t *testing.T) {
	u, _ := mouseApp(t)
	u.observe("tool_start", Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "one"}, {"command": "two"}, {"command": "three"}}}})
	u.observe("tool_end", Item{"id": "batch", "results": []Item{{"result": "first\n[exit 0, 0.1s]"}, {"result": "second\n[exit 0, 0.2s]"}, {"result": "third\n[exit 0, 0.3s]"}}})
	u.frame()
	for _, p := range []cell{{0, 3}, {2, 5}} {
		mouseAt(u, "down", p.col, p.row)
		mouseAt(u, "up", p.col, p.row)
		u.frame()
	}
	got := visibleLines(u.conversation())
	if !strings.HasPrefix(got, " ├─○ Ran 3 shell commands\n │ ├─● $ one") || !strings.Contains(got, ` │ ├─○ $ two
 │ │ │  second
 │ │ ╰─ exit 0 · 0.2s
 │ ╰─● $ three`) || strings.Contains(got, "first") || strings.Contains(got, "third") {
		t.Fatal(got)
	}
}

func TestNarrowCommandTree(t *testing.T) {
	u := screenApp(t)
	u.cancel = func() {}
	u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": "make"}})
	u.tail = "build"
	for _, w := range []int{10, 12, 16, 18} {
		u.screen.Width = w
		for _, open := range []bool{false, true} {
			u.expanded = open
			if got := visibleLines(u.conversation()); got != "" {
				t.Fatal(got)
			}
			rows := u.progress(time.Now())
			got := visibleLines(rows)
			if len(rows) == 0 || (len(rows) > 1) != open || w >= 18 && strings.Contains(got, "make") != open || w >= 16 && strings.Contains(got, "build") != open {
				t.Fatal(got)
			}
			for _, row := range rows {
				if ansi.StringWidth(row) > w {
					t.Fatal(w, got)
				}
			}
		}
	}
}

func TestNarrowCommandAnnotations(t *testing.T) {
	for _, cmd := range []string{"pwd", "pwd\ndate"} {
		u := screenApp(t)
		u.screen.Width = 32
		u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": cmd, "timeout_s": 10}})
		u.observe("tool_end", Item{"id": "cmd", "result": "ok\n[exit 0, 0.1s]"})
		u.commandToggles = map[commandNode]bool{{call: 1}: true}
		if got := visibleLines(u.conversation()); !strings.Contains(got, "$ pwd") || !strings.Contains(got, "0.1s") {
			t.Error(got)
		}
	}
}

func TestFoldDropsOnlyHiddenOutputs(t *testing.T) {
	u, _ := mouseApp(t)
	for _, id := range []string{"first", "second"} {
		u.observe("tool_start", Item{"name": "bash", "id": id, "args": Item{"command": "echo " + id}})
		u.observe("tool_end", Item{"id": id, "result": id + "\n[exit 0, 0.1s]"})
		u.say("between")
	}
	u.key("\x0f")
	u.frame()
	if len(u.outputs.blocks) != 2 {
		t.Fatal(u.outputs.blocks)
	}
	mouseAt(u, "down", 3, 0)
	mouseAt(u, "up", 3, 0)
	u.frame()
	if len(u.outputs.blocks) != 1 || !strings.Contains(visibleLines(u.conversation()), "echo second") {
		t.Fatal(u.outputs.blocks)
	}
}

func TestAgentHeaderTransitions(t *testing.T) {
	u, _ := mouseApp(t)
	u.observe("agent_progress", Item{"id": "a", "status": "running", "task": "Check files"})
	u.cancel = func() {}
	u.checking = true
	u.running = "private command"
	u.rows, _, _ = u.frame()
	mouseAt(u, "down", 4, u.agentView.row)
	mouseAt(u, "up", 4, u.agentView.row)
	u.rows, _, _ = u.frame()
	if got := visibleLines(u.rows); !strings.Contains(got, "Check files") || strings.Contains(got, "private command") {
		t.Fatal(got)
	}
	u.checking = false
	u.running = ""
	u.screen.Height = 8
	u.jobs = []string{"job"}
	u.rows, _, _ = u.frame()
	for range 2 {
		if got := visibleLines(u.rows); !strings.Contains(got, "● Background agents") || strings.Contains(got, "Check files") {
			t.Fatal(got)
		}
		u.refreshActivity(time.Now().Add(time.Second))
	}
	u.cancel = nil
	u.screen.Height = 6
	u.turnsPaused = true
	u.turns = []queuedMessage{{Draft: "later"}}
	u.rows, _, _ = u.frame()
	if got := visibleLines(u.rows); u.agentView.row != 0 || !strings.Contains(got, "Background agents") || strings.Contains(got, "later") {
		t.Fatal(got)
	}
}
