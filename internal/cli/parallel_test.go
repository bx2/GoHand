package cli

import (
	"strings"
	"testing"
	"time"
)

func TestParallelCommandSummary(t *testing.T) {
	u := screenApp(t)
	u.observe("tool_start", Item{"name": "bash", "id": "before", "args": Item{"command": "cat a"}})
	u.observe("tool_end", Item{"id": "before", "result": "first\n[exit 0, 0.1s]"})
	u.observe("tool_start", Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{
		{"command": "head b", "description": "Read another file"},
		{"command": "ls -la", "description": "List files"},
		{"command": "go test ./...", "description": "Run tests"},
	}}})
	if got := visibleLines(u.conversation()); got != " ├─● Read 1 file" {
		t.Fatal(got)
	}
	listed := Item{"result": "listing\n[exit 0, 0.1s]"}
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, listed, nil}})
	u.expanded = true
	if got := visibleLines(u.conversation()); !strings.Contains(got, "$ cat a") || strings.Contains(got, "$ ls -la") || strings.Contains(got, "listing") {
		t.Fatal(got)
	}
	if got := visibleLines(u.progress(time.Now())); strings.Count(got, "running") != 2 || !strings.Contains(got, "$ ls -la") || !strings.Contains(got, "listing") || !strings.Contains(got, "exit 0") || !strings.Contains(got, "1/3 done") {
		t.Fatal(got)
	}
	u.expanded = false
	u.observe("tool_end", Item{"id": "batch", "results": []Item{
		{"result": "second\n[exit 0, 0.2s]"}, listed, {"result": "pass\n[exit 0, 0.3s]"},
	}})
	u.observe("tool_start", Item{"name": "bash", "id": "after", "args": Item{"command": "git status"}})
	u.observe("tool_end", Item{"id": "after", "result": "clean\n[exit 0, 0.1s]"})
	const want = " ├─● Read 2 files, listed 1 directory, ran 2 shell commands"
	rows := u.conversation()
	if visibleLines(rows) != want || !strings.Contains(rows[0], dim+"Read "+bold+"2") {
		t.Fatalf("folded: %q", rows)
	}
	u.expanded = true
	got := visibleLines(u.conversation())
	if strings.Count(got, " │ ├─○ $ ") != 4 || !strings.Contains(got, " │ ╰─○ $ git status") || strings.Contains(got, "Read another file") {
		t.Fatal(got)
	}
	for _, part := range []string{"$ cat a", "first", "$ head b", "second", "$ ls -la", "listing", "$ go test ./...", "pass", "$ git status", "clean"} {
		_, rest, found := strings.Cut(got, part)
		if !found {
			t.Fatalf("missing or out of order %q in %s", part, got)
		}
		got = rest
	}
}

func TestParallelActivity(t *testing.T) {
	u := screenApp(t)
	view := func() string { return visibleLines(u.conversation()) }
	call := Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "cat file"}, {"command": "build"}}}}
	failed := Item{"result": "broken\n[exit 2, 0.1s]"}
	u.observe("tool_start", call)
	u.observe("parallel_progress", Item{"id": "batch", "done": 1, "results": []Item{nil, failed}})
	if got := view(); got != "" {
		t.Fatal(got)
	}
	if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "1/2 done") || strings.Contains(got, "$ build") || strings.Contains(got, "broken") || strings.Contains(got, "exit 2") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := view(); got != "" {
		t.Fatal(got)
	}
	if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "1/2 done") || !strings.Contains(got, "$ cat file") || !strings.Contains(got, "running") || !strings.Contains(got, "$ build") || !strings.Contains(got, "exit 2") || !strings.Contains(got, "broken") {
		t.Fatal(got)
	}
	u.observe("tool_end", call.With(Item{"results": []Item{{"result": "hello\n[exit 0, 0.2s]"}, failed}}))
	u.expanded = false
	if got := view(); !strings.HasPrefix(got, " ├─● Read 1 file, ran 1 shell command · 1 failed") || strings.Contains(got, "$ build") || strings.Contains(got, "broken") || strings.Contains(got, "hello") {
		t.Fatal(got)
	}
	u.expanded = true
	if got := view(); !strings.Contains(got, "cat file") || !strings.Contains(got, "hello") || strings.Count(got, "broken") != 1 || strings.Index(got, "hello") > strings.Index(got, "broken") {
		t.Fatal(got)
	}
	u.expanded = false
	u.observe("tool_start", call)
	u.observe("tool_end", call.With(Item{"result": "invalid batch"}))
	u.observe("tool_start", call)
	u.push("interrupt", "")
	if got := view(); !strings.Contains(got, " ├─ invalid batch") || !strings.Contains(got, "Read 1 file, ran 1 shell command · stopped") || strings.Count(got, "Read 1 file") != 2 {
		t.Fatal(got)
	}
}

func TestParallelSavedTimeline(t *testing.T) {
	u := screenApp(t)
	t.Setenv("NO_COLOR", "1")
	palette(false)
	u.log = []Item{
		{"type": "user", "text": "Check the project"},
		{"type": "tool_call", "name": "parallel", "id": "batch", "args": Item{"commands": []any{
			Item{"command": "make"}, Item{"command": "go test"},
		}}},
		{"type": "tool_result", "id": "batch", "results": []any{
			Item{"result": "broken\n[exit 2, 0.1s]"}, Item{"result": "pass\n[exit 0, 0.3s]"},
		}},
		{"type": "assistant", "text": "Build failed."},
		{"type": "tool_call", "name": "parallel", "id": "next", "args": Item{"commands": []any{
			Item{"command": "rg error"}, Item{"command": "ls"},
		}}},
		{"type": "tool_result", "id": "next", "results": []any{
			Item{"result": "[exit 0, 0.1s]"}, Item{"result": "[exit 0, 0.1s]"},
		}},
		{"type": "finish", "outcome": "replied"},
	}
	rows := u.conversation()
	got := visibleLines(rows)
	if !strings.Contains(got, " ├─● Ran 2 shell commands · 1 failed\n │    $ make") || !strings.Contains(got, " │      broken\n │\n ├─ Build failed.\n │\n ├─● Searched for 1 pattern, listed 1 directory\n │\n ╰─ ✓ Done") || strings.Contains(strings.Join(rows, ""), "[38;") {
		t.Fatal(got)
	}
}

func TestStatusDuringShellCalls(t *testing.T) {
	for _, name := range []string{"bash", "parallel"} {
		t.Run(name, func(t *testing.T) {
			u := screenApp(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("GOHAND_HOME", t.TempDir())
			u.cancel = func() {}
			u.c.Dir = t.TempDir()
			u.push("user", "check")
			args := Item{"command": "echo first"}
			first := Item{"result": "first-result\n[exit 0, 0.1s]"}
			end := first.With(Item{"id": "active"})
			if name == "parallel" {
				args = Item{"commands": []Item{args, {"command": "echo second"}}}
				end = Item{"id": "active", "results": []Item{first, {"result": "second-result\n[exit 0, 0.2s]"}}, "result": "combined-output"}
			}
			u.observe("tool_start", Item{"id": "active", "name": name, "args": args})
			u.submit("/status")
			view := func() string { return visibleLines(u.conversation()) }
			if got := view(); strings.Contains(got, "Running ") || strings.Contains(got, "Ran ") || strings.Contains(got, "/status") || !strings.Contains(got, "Session directory:") || strings.Contains(got, "stopped") {
				t.Fatal(got)
			}
			if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "Running") || strings.Contains(got, "echo first") {
				t.Fatal(got)
			}
			if name == "parallel" {
				u.observe("parallel_progress", Item{"id": "active", "done": 1, "results": []Item{first, nil}})
				u.observe("parallel_progress", Item{"id": "different", "done": 2, "results": end["results"]})
				u.expanded = true
				if got := visibleLines(u.progress(time.Now())); !strings.Contains(got, "1/2 done") || !strings.Contains(got, "first-result") || !strings.Contains(got, "running") || strings.Contains(got, "second-result") {
					t.Fatal(u.activity, got)
				}
				u.expanded = false
			}
			u.observe("tool_end", end)
			u.observe("parallel_progress", Item{"id": "active", "done": 2, "results": end["results"]})
			if got := view(); !strings.Contains(got, "Ran ") || strings.Contains(got, "/status") || !strings.Contains(got, "Session directory:") || strings.Contains(got, "stopped") || strings.Contains(got, "first-result") || strings.Contains(got, "combined-output") || u.activity != "Thinking" {
				t.Fatal(u.activity, got)
			}
			u.expanded = true
			if got := view(); strings.Count(got, "first-result") != 1 || strings.Contains(got, "combined-output") || strings.Contains(got, "stopped") || name == "parallel" && strings.Count(got, "second-result") != 1 {
				t.Fatal(got)
			}
		})
	}
}

func TestToolResultsKeepTheirCallIDs(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.log = []Item{
		{"type": "tool_call", "id": "a", "name": "bash", "args": Item{"command": "old"}},
		{"type": "interrupt"},
		{"type": "tool_call", "id": "a", "name": "bash", "args": Item{"command": "first"}},
		{"type": "shell", "command": "local", "output": "local-result"},
		{"type": "tool_call", "id": "b", "name": "bash", "args": Item{"command": "second"}},
		{"type": "tool_result", "id": "b", "result": "b-result\n[exit 0, 0.1s]"},
		{"type": "tool_result", "id": "a", "result": "a-result\n[exit 0, 0.2s]"},
	}
	got := visibleLines(u.conversation())
	if strings.Count(got, "╰─ stopped") != 1 || strings.Count(got, "a-result") != 1 || strings.Count(got, "b-result") != 1 || !strings.Contains(got, "local-result") || strings.Index(got, "a-result") > strings.Index(got, "local-result") {
		t.Fatal(got)
	}
}

func TestShellGroupAcrossHiddenReasoning(t *testing.T) {
	u := screenApp(t)
	u.observe("tool_start", Item{"name": "parallel", "id": "batch", "args": Item{"commands": []Item{{"command": "one"}, {"command": "two"}}}})
	ok := Item{"result": "[exit 0, 0.1s]"}
	u.observe("tool_end", Item{"id": "batch", "results": []Item{ok, ok}})
	u.log = append(u.log, Item{"type": "reasoning", "text": "next step"})
	u.observe("tool_start", Item{"name": "bash", "id": "after", "args": Item{"command": "three"}})
	u.observe("tool_end", Item{"id": "after", "result": ok.String("result")})
	if got := visibleLines(u.conversation()); got != " ├─● Ran 3 shell commands" {
		t.Fatal(got)
	}
	u.opts.settings = Item{"thinking": "full"}
	before, after, found := strings.Cut(visibleLines(u.conversation()), "next step")
	if !found || !strings.Contains(before, "Ran 2 shell commands") || !strings.Contains(after, "Ran 1 shell command") {
		t.Fatal(before, after)
	}
}

func TestWorkerShellGroupShowsEveryFailure(t *testing.T) {
	u := screenApp(t)
	for i, id := range []string{"one", "two", "three", "four"} {
		if i == 2 {
			u.log = append(u.log, Item{"type": "reasoning", "text": "next step"})
		}
		u.observe("tool_start", Item{"name": "bash", "id": id, "args": Item{"command": id}})
		u.observe("tool_end", Item{"id": id, "result": strings.Repeat("line\n", 9) + "failed " + id + "\n[exit 1, 0.1s]"})
	}
	got := visibleLines(u.layoutFrom(false, &workerPrefix{}).rows)
	if !strings.Contains(got, "Ran 4 shell commands") || !strings.Contains(got, "failed four") || strings.Contains(got, "ctrl+o") {
		t.Fatal(got)
	}
}
