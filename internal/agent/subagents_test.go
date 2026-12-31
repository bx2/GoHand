package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func agentCall(name, id string, args Item) Item {
	return Item{"type": "function_call", "name": name, "call_id": id, "arguments": obj.Compact(args)}
}

// Route by task, never by request arrival order. Parent and children may be
// using the provider simultaneously.
func teamProvider(t *testing.T, a *Agent, respond func(context.Context, Item, string, map[string]string) []Item) {
	t.Helper()
	a.Client.HTTP.Transport = transport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body Item
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		input := body.Objects("input")
		task := model.Text(input[0]["content"])
		if prefix, stamped, ok := strings.Cut(task, "[sent "); ok {
			_, text, _ := strings.Cut(stamped, "]\n")
			task = prefix + text
		}
		results := map[string]string{}
		for _, it := range input {
			if id := model.AnswerID(it); id != "" {
				results[id] = it.String("output")
			}
		}
		reply := respond(r.Context(), body, task, results)
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		usage := Item{"input_tokens": 100, "output_tokens": 10, "cost_usd": 0.01, "input_tokens_details": Item{"cached_tokens": 50}}
		text := obj.Compact(Item{"status": "completed", "output": reply, "usage": usage})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(text))}, nil
	})
}

func spawnedID(t *testing.T, raw string) string {
	t.Helper()
	var data Item
	if err := json.Unmarshal([]byte(raw), &data); err != nil || data.String("id") == "" {
		t.Errorf("invalid spawn result: %s", raw)
	}
	return data.String("id")
}

func TestSubagentsAndParentRunParallelCommands(t *testing.T) {
	a, _ := conversation(t, nil)
	// No one can finish a batch until all six commands (including the
	// parent's) have written to the shared working directory.
	batch := func(task string) Item {
		cmd := func(n int) Item {
			return Item{"command": fmt.Sprintf(`echo "$GOHAND_SESSION" > %s%d; while [ "$(ls parent? alpha? beta? 2>/dev/null | wc -l)" -ne 6 ]; do sleep .02; done; echo %s-%d`, task, n, task, n), "description": "Create file and wait for peers", "timeout_s": 5}
		}
		return parallelCall("batch", cmd(1), cmd(2))
	}
	key := a.Session.CacheID
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		task, ok := strings.CutPrefix(task, "Environment, instructions, skills and MCP\n")
		if !ok || req.String("prompt_cache_key") != key || !slices.ContainsFunc(req.Objects("tools"), func(it Item) bool { return it["name"] == "parallel" }) {
			t.Errorf("missing inherited context, cache key or parallel for %s", task)
		}
		if task == "parent" {
			if results["a"] == "" {
				return []Item{agentCall("spawn_agent", "a", Item{"task": "alpha", "effort": "medium", "model": "other-model"}), agentCall("spawn_agent", "b", Item{"task": "beta"}), batch(task)}
			}
			if !strings.Contains(results["batch"], "parent-2") {
				t.Errorf("parent did not overlap: %v", results)
			}
			if results["wait"] == "" {
				ids := []string{spawnedID(t, results["b"]), spawnedID(t, results["a"])}
				return []Item{agentCall("list_agents", "list", Item{}), agentCall("wait_agent", "wait", Item{"ids": ids}), agentCall("wait_agent", "again", Item{})}
			}
			var reports []Item
			if err := json.Unmarshal([]byte(results["wait"]), &reports); err != nil || len(reports) != 2 || reports[0]["result"] != "beta report" || reports[1]["result"] != "alpha report" || reports[1].Get("usage").Int("model_calls") != 2 || !strings.Contains(results["list"], "beta") || strings.Contains(obj.Compact(req["input"]), "alpha-1") {
				t.Errorf("wrong parent output: %v", results)
			}
			return []Item{say("finished")}
		}
		if task == "alpha" && (req["model"] != "other-model" || req.Get("reasoning")["effort"] != "medium") {
			t.Error("model/effort override missing")
		}
		if task == "beta" && (req["model"] == "other-model" || req.Get("reasoning")["effort"] == "medium") {
			t.Error("override leaked to sibling")
		}
		if results["batch"] == "" {
			return []Item{batch(task)}
		}
		if !strings.Contains(results["batch"], task+"-2") {
			t.Errorf("child did not overlap: %v", results)
		}
		return []Item{say(task + " report")}
	})
	var progress []string
	a.Notify = func(kind string, d Item) {
		if kind == "agent_progress" {
			progress = append(progress, d.String("status"))
		}
	}
	var calls int
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out := a.RunTurn(ctx, Turn{Message: Message{Text: "parent"}, InitialContext: func() (string, error) { calls++; return "Environment, instructions, skills and MCP\n", nil }})
	if !out.OK() || out.Summary != "finished" || calls != 1 || !slices.Contains(progress, "done") {
		t.Fatal(out, calls, progress)
	}
	paths := map[string]bool{}
	for _, task := range []string{"parent", "alpha", "beta"} {
		p := strings.TrimSpace(files.Text(filepath.Join(a.Config.Dir, task+"1")))
		if p == "" || paths[p] || !files.Exists(filepath.Join(p, "transcript.json")) || strings.TrimSpace(files.Text(filepath.Join(a.Config.Dir, task+"2"))) != p {
			t.Fatal("session isolation", p, paths)
		}
		paths[p] = true
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	m := s.State
	if m.Calls != 7 || m.Tools != 8 || m.Bash != 6 || m.Input != 700 || m.Cached != 350 || m.Output != 70 || m.Cost != 0.07 || m.Turn != 3 || m.Context != 100 || m.LastResponse.Input != 100 {
		t.Fatal(m)
	}
	charges := 0
	err = s.ModelCalls(time.Time{}, func(_ string, u session.Usage, known bool) { charges += u.Calls })
	if err != nil || charges != 7 || len(session.List("", false)) != 1 {
		t.Fatal("usage charged incorrectly", charges, err)
	}
}

func TestSubagentMessageDuringFinalResponse(t *testing.T) {
	a, _ := conversation(t, nil)
	active, release := make(chan struct{}), make(chan struct{})
	var acknowledged atomic.Bool
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			if strings.Contains(obj.Compact(req["input"]), "additional instruction") {
				acknowledged.Store(true)
				return []Item{say("follow-up finished")}
			}
			close(active)
			select {
			case <-ctx.Done():
			case <-release:
			}
			return []Item{say("first reply")}
		}
		if results["spawn"] == "" {
			return []Item{agentCall("spawn_agent", "spawn", Item{"task": "child"})}
		}
		if results["send"] == "" {
			select {
			case <-active:
			case <-ctx.Done():
			}
			return []Item{agentCall("send_message", "send", Item{"id": spawnedID(t, results["spawn"]), "message": "additional instruction"})}
		}
		if results["wait"] == "" {
			close(release)
			return []Item{agentCall("wait_agent", "wait", Item{})}
		}
		if !strings.Contains(results["wait"], "follow-up finished") {
			t.Error(results)
		}
		return []Item{say("done")}
	})
	submit(t, a, "parent")
	if !acknowledged.Load() {
		t.Fatal("follow-up lost")
	}
}

func TestCancelNestedAgents(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%v", interrupt), func(t *testing.T) {
			a, _ := conversation(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, exited := make(chan struct{}), make(chan struct{})
			teamProvider(t, a, func(request context.Context, req Item, task string, results map[string]string) []Item {
				switch task {
				case "grandchild":
					close(started)
					<-request.Done()
					close(exited)
					return nil
				case "child":
					return []Item{agentCall("spawn_agent", "nested", Item{"task": "grandchild"}), agentCall("wait_agent", "join", Item{}), call("late", "touch should-not-run")}
				}
				if results["start"] == "" {
					return []Item{agentCall("spawn_agent", "start", Item{"task": "child"})}
				}
				if results["stop"] == "" {
					select {
					case <-started:
					case <-request.Done():
						return nil
					}
					if interrupt {
						cancel()
						return nil
					}
					return []Item{agentCall("stop_agent", "stop", Item{"id": spawnedID(t, results["start"])})}
				}
				if !strings.Contains(results["stop"], "stopped") {
					t.Error(results)
				}
				return []Item{say("ok")}
			})
			out := a.Submit(ctx, Message{Text: "parent"}, false)
			if interrupt != (out.Status == "interrupted") || (!interrupt && !out.OK()) || files.Exists(filepath.Join(a.Config.Dir, "should-not-run")) {
				t.Fatal(out)
			}
			if !interrupt {
				select {
				case <-exited:
					t.Fatal("stopping one worker also stopped its descendant")
				default:
				}
				a.Close()
			}
			select {
			case <-exited:
			default:
				t.Fatal("descendant was not joined")
			}
		})
	}
}

func TestSubagentInheritsModelAndEffort(t *testing.T) {
	for _, opts := range []Item{{}, {"model": "inherit", "effort": "inherit"}, {"model": nil, "effort": nil}} {
		t.Run(obj.Compact(opts), func(t *testing.T) {
			a, requests := conversation(t, Item{"model": "custom-model", "reasoning_effort": "high"},
				[]Item{agentCall("spawn_agent", "spawn", opts.With(Item{"task": "child"})), agentCall("wait_agent", "wait", Item{})},
				[]Item{say("child done")}, []Item{say("answer")})
			submit(t, a, "parent")
			if len(*requests) != 3 {
				t.Fatalf("child didn't run: %d calls", len(*requests))
			}
			child := (*requests)[1]
			if child["model"] != "custom-model" || child.Get("reasoning")["effort"] != "high" {
				t.Errorf("child model or effort changed: %v %v", child["model"], child["reasoning"])
			}
			for _, tool := range child.Objects("tools") {
				if (tool["name"] == "spawn_agent" || tool["name"] == "wait_agent") && tool["strict"] != false {
					t.Errorf("Responses may require optional arguments: %v", tool)
				}
			}
		})
	}
}

func TestSubagentSharedCost(t *testing.T) {
	const limit = 0.002
	a, requests := conversation(t, Item{"max_cost_usd": limit}, []Item{agentCall("spawn_agent", "spawn", Item{"task": "child"}), agentCall("wait_agent", "join", Item{})}, []Item{say("report")}, []Item{say("answer")})
	a.Config.Pricing = Item{"input": 0.00001, "output": 0.00001}
	out := a.Submit(t.Context(), Message{Text: "root"}, false)
	if out.Status != "stopped_max_cost" || len(*requests) != 2 || a.Session.State.Cost < limit {
		t.Fatal(out, a.Session.State)
	}
}

func TestSubagentOutlivesParentTurn(t *testing.T) {
	a, _ := conversation(t, nil)
	t.Cleanup(a.Close)
	release := make(chan struct{})
	ready := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
				t.Error("worker cancelled by normal foreground completion")
			}
			return []Item{say("report while idle")}
		}
		if results["spawn"] == "" {
			return []Item{agentCall("spawn_agent", "spawn", Item{"task": "child"})}
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil
		}
		input := obj.Compact(req["input"])
		if strings.Contains(input, "another turn") {
			if strings.Count(input, "report while idle") != 1 {
				t.Errorf("expected one automatic report: %s", input)
			}
			return []Item{say("received")}
		}
		return []Item{say("still running")}
	})
	submit(t, a, "parent")
	if a.Session.State.Calls != 2 {
		t.Fatal(a.Session.State)
	}
	if err := a.Session.Remove(false); !errors.Is(err, files.ErrBusy) {
		t.Fatalf("unprotected worker: %v", err)
	}
	if err := a.Session.WithWriter(func(session.Session) error { return nil }); !errors.Is(err, files.ErrBusy) {
		t.Fatalf("concurrent writer: %v", err)
	}
	close(release)
	select {
	case <-a.team.children[0].run.done:
	case <-time.After(4 * time.Second):
		t.Fatal("worker stalled")
	}
	if d := a.team.children[0].worker.encoded; d.formatted != nil || d.split != 0 || d.full == "" || d.prefix == "" {
		t.Fatal("idle worker should retain only transcript digests")
	}
	if len(a.TakePending()) != 0 {
		t.Fatal("agent report became a user prompt")
	}
	s, err := session.Open(a.Session.Path)
	if err != nil || s.State.Calls != 3 || s.State.Cost != 0.03 {
		t.Fatal(s.State, err)
	}
	submit(t, a, "another turn")
	if a.Session.State.Calls != 4 || a.Session.State.Cost != 0.04 {
		t.Fatal(a.Session.State)
	}
}

func TestSubagentWaitYieldsToNewInstructions(t *testing.T) {
	a, _ := conversation(t, nil)
	active := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			close(active)
			<-ctx.Done()
			return nil
		}
		if results["spawn"] == "" {
			return []Item{agentCall("spawn_agent", "spawn", Item{"task": "child"}), agentCall("wait_agent", "wait", Item{})}
		}
		if results["cancel"] == "" {
			if !strings.Contains(results["wait"], "running") || !strings.Contains(obj.Compact(req["input"]), "please cancel") {
				t.Errorf("no follow-up: %v", results)
			}
			return []Item{agentCall("stop_agent", "cancel", Item{"id": spawnedID(t, results["spawn"])})}
		}
		return []Item{say("done")}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	go func() {
		select {
		case <-active:
			a.Queue(Message{Text: "please cancel"})
		case <-ctx.Done():
		}
	}()
	if out := a.Submit(ctx, Message{Text: "parent"}, false); !out.OK() {
		t.Fatal(out)
	}
}

func TestInvalidSubagentArguments(t *testing.T) {
	a, requests := conversation(t, nil, []Item{
		agentCall("spawn_agent", "blank", Item{"task": " "}),
		agentCall("spawn_agent", "extra", Item{"task": "write", "other": false}),
		agentCall("spawn_agent", "effort", Item{"task": "work", "effort": "invalid"}),
		agentCall("send_message", "send", Item{"id": "unknown", "message": "new"}),
		agentCall("wait_agent", "invalid", Item{"ids": []any{"unknown"}}),
		agentCall("wait_agent", "empty", Item{"ids": []any{}}),
		agentCall("stop_agent", "missing", Item{}),
	}, []Item{say("ok")})
	submit(t, a, "parent")
	if len(*requests) != 2 || files.Exists(a.Session.File("agents")) || len(model.Open(a.items)) > 0 {
		t.Fatal("invalid requests created a child or left a tool unfinished")
	}
}
