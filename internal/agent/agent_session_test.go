package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestWorkerMailAcrossTurnsAndSiblings(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		input := obj.Compact(req["input"])
		switch task {
		case "backend":
			if !strings.Contains(input, "another assignment") {
				return []Item{say("remember: indigo")}
			}
			if strings.Count(input, "remember: indigo") != 1 {
				t.Error("worker was not resumed with its original history")
			}
			if results["list"] == "" {
				return []Item{agentCall("list_agents", "list", Item{})}
			}
			if results["note"] == "" {
				var directory []Item
				if json.Unmarshal([]byte(results["list"]), &directory) != nil || len(directory) != 3 || directory[0]["id"] != "root" || !directory[1].Bool("self") || directory[2]["parent"] != "root" {
					t.Error(results)
					return nil
				}
				return []Item{agentCall("send_message", "note", Item{"id": directory[2]["id"], "message": "use indigo"}), agentCall("send_message", "up", Item{"id": "parent", "message": "contract ready"})}
			}
			return []Item{say("backend finished")}
		case "frontend":
			if !strings.Contains(input, "use indigo") {
				return []Item{say("first draft")}
			}
			if !strings.Contains(input, "first draft") || strings.Count(input, "use indigo") != 1 {
				t.Error(input)
			}
			return []Item{say("frontend finished")}
		default:
			if results["one"] == "" {
				return []Item{agentCall("spawn_agent", "one", Item{"task": "backend"}), agentCall("spawn_agent", "two", Item{"task": "frontend"}), agentCall("wait_agent", "joined", Item{})}
			}
			if !strings.Contains(input, "resume now") {
				return []Item{say("both idle")}
			}
			if results["resume"] == "" {
				return []Item{agentCall("send_message", "resume", Item{"id": spawnedID(t, results["one"]), "message": "another assignment"})}
			}
			if strings.Contains(input, "next user prompt") {
				for _, want := range []string{"contract ready", "backend finished", "frontend finished"} {
					if strings.Count(input, want) != 1 {
						t.Errorf("expected one %q: %s", want, input)
					}
				}
			}
			return []Item{say("ok")}
		}
	})
	submit(t, a, "root")
	submit(t, a, "resume now")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	a.Drain(ctx)
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	submit(t, a, "next user prompt")
	if !slices.Equal(a.Session.Prompts(), []string{"root", "resume now", "next user prompt"}) {
		t.Fatal(a.Session.Prompts())
	}
	if got := a.Workers(); len(got) != 2 || got[0].Get("usage").Int("model_calls") != 4 || got[1].Get("usage").Int("model_calls") != 2 {
		t.Fatal(got)
	}
	if m := a.Session.State; m.Calls != 11 || m.Workers.Calls != 6 || m.Input != 1100 || m.Cost != 0.11 || m.Context != 100 {
		t.Fatal(m)
	}
}

func TestStopWorkerThenResume(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	started := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			if strings.Contains(obj.Compact(req["input"]), "try again") {
				return []Item{say("worker resumed")}
			}
			close(started)
			<-ctx.Done()
			return nil
		}
		if results["s"] == "" {
			return []Item{agentCall("spawn_agent", "s", Item{"task": "child"})}
		}
		id := spawnedID(t, results["s"])
		if results["stop"] == "" {
			select {
			case <-started:
			case <-ctx.Done():
				return nil
			}
			return []Item{agentCall("stop_agent", "stop", Item{"id": id}), agentCall("send_message", "resume", Item{"id": id, "message": "try again"}), agentCall("wait_agent", "wait", Item{})}
		}
		if !strings.Contains(results["stop"], "stopped") || !strings.Contains(results["wait"], "worker resumed") || !strings.Contains(results["resume"], "Resumed") {
			t.Error(results)
		}
		return []Item{say("finished")}
	})
	submit(t, a, "root")
	if len(a.Workers()) != 1 || a.hasPending() || a.Session.State.Calls != 4 || a.Session.State.Workers.Calls != 1 {
		t.Error(a.Workers(), a.Session.State)
	}
}

func TestInterruptedWaitPreservesCompletedReport(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waiting := make(chan struct{})
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" && d["id"] == "wait" {
			close(waiting)
		}
	}
	var next string
	teamProvider(t, a, func(request context.Context, req Item, task string, results map[string]string) []Item {
		switch task {
		case "quick":
			return []Item{say("completed report")}
		case "slow":
			<-request.Done()
			return nil
		}
		if results["one"] == "" {
			return []Item{agentCall("spawn_agent", "one", Item{"task": "quick"}), agentCall("spawn_agent", "two", Item{"task": "slow"}), agentCall("wait_agent", "wait", Item{})}
		}
		next = obj.Compact(req["input"])
		return []Item{say("done")}
	})
	done := make(chan Outcome, 1)
	go func() { done <- a.Submit(ctx, Message{Text: "root"}, false) }()
	select {
	case <-waiting:
	case out := <-done:
		t.Fatal("wait never started", out)
	}
	a.team.mu.Lock()
	first := a.team.children[0].run
	a.team.mu.Unlock()
	<-first.done
	cancel()
	if out := <-done; out.Status != "interrupted" {
		t.Fatal(out)
	}
	submit(t, a, "continue")
	if strings.Count(next, "completed report") != 1 {
		t.Fatalf("expected one completed report in %s", next)
	}
}

func TestUnrecordedStopPreservesReport(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("completed report")})
	defer a.Close()
	id := spawnedID(t, a.spawn(t.Context(), Item{"task": "child"}))
	a.Drain(t.Context())
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" {
			// Make the result append fail after the call has been recorded.
			a.Session.Path = a.Session.File(session.HistoryFile)
		}
	}
	call := model.Call{ID: "stop", Name: "stop_agent", Args: Item{"id": id}}
	if err := a.tool(t.Context(), call, 1, true); err == nil {
		t.Fatal("expected journal error")
	}
	if !a.hasPending() {
		t.Fatal("stop consumed the report without recording its result")
	}
}

func TestWorkerMessageBreaksParentWait(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			if results["ask"] == "" {
				return []Item{agentCall("send_message", "ask", Item{"id": "root", "message": "question for root"})}
			}
			<-ctx.Done()
			return nil
		}
		if results["s"] == "" {
			return []Item{agentCall("spawn_agent", "s", Item{"task": "child"}), agentCall("wait_agent", "wait", Item{})}
		}
		if !strings.Contains(results["wait"], "running") || strings.Count(obj.Compact(req["input"]), "question for root") != 1 {
			t.Error(results)
		}
		return []Item{say("responding")}
	})
	submit(t, a, "root")
	if !slices.Equal(a.Session.Prompts(), []string{"root"}) {
		t.Fatal(a.Session.Prompts())
	}
}

func TestDrainJoinsDetachedGrandchild(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	started, exit := make(chan struct{}), make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "nested" {
			close(started)
			<-ctx.Done()
			close(exit)
			return nil
		}
		if results["s"] == "" {
			next := "child"
			if task == "child" {
				next = "nested"
			}
			return []Item{agentCall("spawn_agent", "s", Item{"task": next})}
		}
		return []Item{say("finished")}
	})
	submit(t, a, "root")
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("grandchild not started")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.Drain(ctx)
	select {
	case <-exit:
	default:
		t.Fatal("drain did not join descendant")
	}
	for _, w := range a.Workers() {
		if w["status"] == "running" {
			t.Fatal(w)
		}
	}
	s, err := session.Open(a.Session.Path)
	if err != nil || s.State.Calls != a.Session.State.Calls || s.State.Tools != a.Session.State.Tools {
		t.Fatal(err, s.State, a.Session.State)
	}
}

// Deliver at the first progress event, before the worker enters RunTurn.
// A fast follow-up must not precede the task or replace it after an early stop.
func TestWorkerStartupHandoff(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "message", true: "stop_then_resume"}[stop], func(t *testing.T) {
			a, _ := conversation(t, nil)
			defer a.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var id string
			a.Notify = func(kind string, d Item) {
				if kind != "agent_progress" || d["activity"] != "Starting" || id != "" {
					return
				}
				id = d.String("id")
				if stop {
					a.StopWorker(id)
				} else {
					a.MessageWorker(ctx, id, "follow-up")
				}
			}
			teamProvider(t, a, func(_ context.Context, req Item, first string, _ map[string]string) []Item {
				if first != "project instructions\ninitial task" || strings.Count(obj.Compact(req["input"]), "follow-up") != 1 {
					t.Errorf("lost or reordered initial context: %s", obj.Compact(req["input"]))
				}
				return []Item{say("complete")}
			})
			a.initial = func() (string, error) { return "project instructions\n", nil }
			if raw := a.spawn(ctx, Item{"task": "initial task"}); !strings.Contains(raw, `"started"`) {
				t.Fatal(raw)
			}
			a.Drain(ctx)
			if stop {
				if a.Workers()[0]["status"] != "stopped" || a.Session.State.Calls != 0 {
					t.Fatal(a.Workers())
				}
				if got := a.MessageWorker(ctx, id, "follow-up"); got != "Resumed "+id {
					t.Fatal(got)
				}
				a.Drain(ctx)
			}
			if ctx.Err() != nil || a.Workers()[0]["status"] != "done" || a.Session.State.Calls != 1 {
				t.Fatal(ctx.Err(), a.Workers())
			}
		})
	}
}
