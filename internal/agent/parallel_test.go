package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
)

func parallelCall(id string, commands ...Item) Item {
	return Item{"type": "function_call", "name": "parallel", "call_id": id, "arguments": obj.Compact(Item{"commands": commands})}
}

func TestParallelOverlapAndOrder(t *testing.T) {
	// The first command can't finish until the second completes and the
	// progress event arrives. Serial execution would time out, not just run slower.
	group := parallelCall("batch",
		Item{"command": `test -e before || exit 3; while ! test -e release; do sleep .01; done; echo first; touch after`, "timeout_s": 3, "description": "Wait for the other command"},
		Item{"command": `test -e before || exit 4; echo second; exit 7`, "description": "Fail independently"},
	)
	a, requests := conversation(t, nil, []Item{call("start", "touch before"), group, call("end", "test -e after && echo third")}, []Item{say("ok")})
	var events []string
	a.Notify = func(kind string, d Item) {
		if d["id"] != "batch" {
			return
		}
		events = append(events, kind)
		if kind == "parallel_progress" {
			results := d.Objects("results")
			if len(results) != 2 || results[0] != nil || results[1].Int("exit_code") != 7 {
				t.Errorf("unexpected completion: %v", results)
			}
			if err := os.WriteFile(filepath.Join(a.Config.Dir, "release"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit(t, a, "check")
	if got := strings.Join(events, ","); got != "tool_start,parallel_progress,tool_end" {
		t.Fatal(got)
	}
	if a.Session.State.Tools != 3 || a.Session.State.Bash != 4 || len(*requests) != 2 {
		t.Fatal(a.Session.State, len(*requests))
	}
	var outputs []Item
	for _, it := range (*requests)[1].Objects("input") {
		if model.AnswerID(it) != "" {
			outputs = append(outputs, it)
		}
	}
	if len(outputs) != 3 || model.AnswerID(outputs[1]) != "batch" || !strings.Contains(outputs[2].String("output"), "third") {
		t.Fatal(outputs)
	}
	text := outputs[1].String("output")
	if !strings.HasPrefix(text, "[1]\nfirst\n[exit 0,") || !strings.Contains(text, "\n\n[2]\nsecond\n[exit 7,") {
		t.Fatal(text)
	}
	var results []Item
	for _, event := range a.Session.Visible() {
		if event["id"] == "batch" && event["type"] == "tool_result" {
			results = event.Objects("results")
		}
	}
	if len(results) != 2 || results[0]["output"] == results[1]["output"] || results[1].Int("exit_code") != 7 {
		t.Fatal(results)
	}
	for i, word := range []string{"first", "second"} {
		if !strings.HasSuffix(files.Text(results[i].String("output")), "\n"+word+"\n") {
			t.Fatalf("wrong log for %s: %v", word, results[i])
		}
	}
}

func TestParallelInvalidBatchRunsNothing(t *testing.T) {
	a, _ := conversation(t, nil)
	cmd := Item{"command": "touch ran", "description": "Should not run"}
	tooMany := make([]Item, model.MaxParallelCommands+1)
	for i := range tooMany {
		tooMany[i] = cmd
	}
	for i, commands := range []any{
		nil, "not an array", []Item{}, []Item{cmd}, tooMany, []any{cmd, nil, cmd},
		[]Item{cmd, {}}, []Item{cmd, {"command": " "}}, []Item{cmd, {"command": 1}},
		[]Item{cmd, cmd.With(Item{"timeout_s": 0})}, []Item{cmd, cmd.With(Item{"timeout_s": 86401})},
		[]Item{cmd, cmd.With(Item{"commands": []Item{cmd}})}, []Item{cmd, cmd.With(Item{"description": 42})},
		[]Item{cmd, cmd.With(Item{"timeout_s": 1.5})}, []Item{cmd, cmd.With(Item{"timeout_s": nil})},
	} {
		call := model.Call{ID: fmt.Sprint(i), Name: "parallel", Args: obj.Compact(Item{"commands": commands})}
		if err := a.tool(t.Context(), call, i+1, true); err != nil {
			t.Fatal(err)
		}
		if it := a.items[i]; model.AnswerID(it) != call.ID || !strings.Contains(it.String("output"), "nothing was run") {
			t.Fatal(i, it)
		}
	}
	if a.Session.State.Bash != 0 || files.Exists(filepath.Join(a.Config.Dir, "ran")) {
		t.Fatal("an invalid batch had side effects")
	}
}

func TestParallelHooksTimeoutAndLimits(t *testing.T) {
	group := parallelCall("batch",
		Item{"command": `echo blocked > ran`, "description": "Test hook rejection"},
		Item{"command": `sleep 60`, "timeout_s": 1, "description": "Test per-command timeout"},
		Item{"command": `printf '0123456789abcdefghij'`, "description": "Print long output"},
	)
	a, _ := conversation(t, nil, []Item{group}, []Item{say("ok")})
	a.Config.OutputLimit = 30
	if err := config.Save(Item{"hooks": Item{
		"pre_bash":  `if grep -q 'echo blocked'; then echo denied >&2; exit 1; fi`,
		"post_bash": `echo done >> finished`,
	}}); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "check")
	var results []Item
	for _, e := range a.Session.Visible() {
		if e["type"] == "tool_result" {
			results = e.Objects("results")
		}
	}
	if a.Session.State.Bash != 2 || len(results) != 3 || results[0]["result"] != "bash: blocked by hook: denied" || !results[1].Bool("killed") || !strings.Contains(results[2].String("result"), "10 chars truncated") {
		t.Fatal(results)
	}
	if files.Exists(filepath.Join(a.Config.Dir, "ran")) || files.Text(filepath.Join(a.Config.Dir, "finished")) != "done\ndone\n" || !strings.HasSuffix(files.Text(results[2].String("output")), "0123456789abcdefghij") {
		t.Fatal("missing hooks or full log")
	}
}

func TestParallelCancellation(t *testing.T) {
	group := parallelCall("batch",
		Item{"command": "echo $$ > p1; exec sleep 60", "description": "Wait one"},
		Item{"command": "echo $$ > p2; exec sleep 60", "description": "Wait two"},
	)
	a, _ := conversation(t, nil, []Item{group, call("late", "touch ran")})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan Outcome, 1)
	dir := a.Config.Dir
	go func() { done <- a.Submit(ctx, Message{Text: "cancel"}, false) }()
	for files.Text(filepath.Join(dir, "p1")) == "" || files.Text(filepath.Join(dir, "p2")) == "" {
		select {
		case <-ctx.Done():
			t.Fatal("both jobs did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome.Status != "interrupted" || len(model.Open(a.items)) != 0 || files.Exists(filepath.Join(dir, "ran")) {
			t.Fatal(outcome, a.items)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not join the batch")
	}
}
