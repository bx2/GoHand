package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func waitFile(ctx context.Context, path string) bool {
	for !files.Exists(path) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
	return true
}

func TestActorHandsKeepWorking(t *testing.T) {
	for _, variant := range []string{"user", "worker", "parallel", "background"} {
		t.Run(variant, func(t *testing.T) {
			a, _ := conversation(t, nil)
			defer a.Close()
			if err := a.EnableActors(0); err != nil {
				t.Fatal(err)
			}
			dir := a.Config.Dir
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			done := make(chan bool, 1)
			if variant != "background" {
				go func() {
					if !waitFile(ctx, filepath.Join(dir, "running")) {
						done <- false
						return
					}
					if variant == "worker" {
						a.post("sibling", Item{"message": "change now"}, nil)
					} else {
						a.Queue(Message{Text: "change now"})
					}
					done <- true
				}()
			}
			cmd := Item{"command": "touch running; until test -e released; do sleep .01; done; echo processed > completed; printf 'OUT%s' COME"}
			teamProvider(t, a, func(_ context.Context, req Item, _ string, result map[string]string) []Item {
				input := obj.Compact(req["input"])
				if result["slow"] == "" {
					if variant == "parallel" {
						return []Item{parallelCall("slow", cmd, Item{"command": "printf 'SECOND%s' HALF"})}
					}
					return []Item{agentCall("bash", "slow", cmd.With(Item{"background": variant == "background"}))}
				}
				if result["release"] == "" {
					if !strings.Contains(result["slow"], "Running job") || files.Exists(filepath.Join(dir, "completed")) || variant != "background" && !strings.Contains(input, "change now") {
						t.Error("mind was blocked or missed the new message")
					}
					return []Item{call("release", "touch released"), agentCall("wait_event", "listen", Item{"timeout_s": 2})}
				}
				if strings.Count(input, "OUTCOME") != 1 || variant == "parallel" && !strings.Contains(input, "SECONDHALF") || len(model.Open(req.Objects("input"))) != 0 {
					t.Error("missing, repeated or unpaired command output")
				}
				return []Item{say("ok")}
			})
			out := a.Submit(ctx, Message{Text: "start"}, false)
			a.Drain(ctx)
			if !out.OK() || variant != "background" && !<-done || !files.Exists(filepath.Join(dir, "completed")) {
				t.Fatal(out)
			}
			if a.Session.State.Calls != 3 || a.hasPending() || len(a.team.jobs) != 0 {
				t.Fatal(a.Session.State.Calls, a.hasPending())
			}
		})
	}
}

func TestActorStandbys(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(2); err != nil {
		t.Fatal(err)
	}
	var id string
	teamProvider(t, a, func(_ context.Context, req Item, task string, result map[string]string) []Item {
		if !strings.HasPrefix(task, "environment ") || !strings.Contains(obj.Compact(req["tools"]), "wait_event") {
			t.Error("missing environment or tools")
		}
		if task != "environment root" {
			if strings.Contains(obj.Compact(req["input"]), "second question") {
				return []Item{say("again")}
			}
			if !strings.Contains(task, "first question") {
				t.Errorf("unexpected activation: %q", task)
			}
			return []Item{say("answered")}
		}
		if id == "" {
			workers := a.Workers()
			if len(workers) != 2 || workers[0]["status"] != "idle" || workers[1]["status"] != "idle" {
				t.Error(workers)
				return []Item{say("missing")}
			}
			id = workers[0].String("id")
			if !strings.Contains(obj.Compact(req["tools"]), id) {
				t.Error("missing standby advertisement")
			}
			return []Item{say("no work yet")}
		}
		if result["first"] == "" {
			return []Item{agentCall("send_message", "first", Item{"id": id, "message": "first question"}), agentCall("wait_agent", "wait", Item{})}
		}
		if !strings.Contains(result["wait"], "answered") || strings.Contains(result["wait"], "idle") {
			t.Error(result)
		}
		return []Item{say("done")}
	})
	out := a.RunTurn(t.Context(), Turn{Message: Message{Text: "root"}, InitialContext: func() (string, error) { return "environment ", nil }})
	if !out.OK() || a.Session.State.Calls != 1 || id == "" {
		t.Fatal(out, id, a.Session.State.Calls)
	}
	submit(t, a, "ask it")
	if !strings.HasPrefix(a.MessageWorker(t.Context(), id, "second question"), "Resumed") {
		t.Fatal("failed to resume")
	}
	a.Drain(t.Context())
	if w := a.Workers(); w[0].Get("usage").Int("model_calls") != 2 || w[1]["status"] != "idle" || a.Session.State.Calls != 5 {
		t.Fatal(w, a.Session.State.Calls)
	}
}

func TestActorExit(t *testing.T) {
	for _, action := range []string{"cancel", "close", "drain"} {
		t.Run(action, func(t *testing.T) {
			a, _ := conversation(t, nil, []Item{agentCall("bash", "bg", Item{"command": "touch started; until test -e release; do sleep .01; done; touch completed; echo drained", "background": true})}, []Item{say("started")})
			defer a.Close()
			if err := a.EnableActors(0); err != nil {
				t.Fatal(err)
			}
			var id string
			var finished Item
			a.Notify = func(kind string, d Item) {
				if kind == "job_start" {
					id = d.String("job_id")
				} else if kind == "job_end" {
					finished = d
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			submit(t, a, "start")
			if id == "" || !waitFile(ctx, filepath.Join(a.Config.Dir, "started")) {
				t.Fatal("failed to start")
			}
			if err := a.Session.Remove(false); !errors.Is(err, files.ErrBusy) {
				t.Fatalf("unprotected job: %v", err)
			}
			switch action {
			case "cancel":
				if a.cancelJob(id) != "cancellation requested" {
					t.Fatal("cancel failed")
				}
			case "close":
				a.Close()
			case "drain":
				if err := os.WriteFile(filepath.Join(a.Config.Dir, "release"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			a.Drain(ctx)
			if finished["job_id"] != id || finished.String("result") == "" || action == "drain" && !strings.Contains(finished.String("result"), "drained") {
				t.Fatal("missing job completion output", finished)
			}
			reopened, err := session.Open(a.Session.Path)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, e := range reopened.Visible() {
				if e["type"] == "tool_result" && e["id"] == "bg" {
					count++
					if e["job_id"] != nil || e["result"] != finished["result"] {
						t.Fatalf("reopened receipt: %v, want %v", e, finished)
					}
				}
			}
			if count != 1 {
				t.Fatalf("got %d background results", count)
			}
			events := activityEvents(t, a)
			if len(events) != 3 || events[0]["event"] != "job_started" || events[1]["event"] != "job_finished" || events[2]["kind"] != "result" {
				t.Fatal(events)
			}
			for _, e := range events {
				if e["job_id"] != id {
					t.Fatal(e)
				}
			}
			if ctx.Err() != nil || len(a.team.jobs) != 0 || a.Session.State.Calls != 2 || files.Exists(filepath.Join(a.Config.Dir, "completed")) != (action == "drain") {
				t.Fatal("incorrect handoff or shutdown")
			}
		})
	}
}

// A fast result posted during inference must not force every subsequent
// synchronous command to return a receipt, producing yet another queued job.
func TestImmediateRootInterruptJoinsWorkersAndJobs(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(0); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, _ Item, task string, results map[string]string) []Item {
		if task == "child" {
			close(started)
			<-ctx.Done()
			return nil
		}
		if results["spawn"] == "" {
			return []Item{
				agentCall("spawn_agent", "spawn", Item{"task": "child"}),
				agentCall("bash", "job", Item{"command": "sleep 60", "background": true}),
			}
		}
		return []Item{say("started")}
	})
	submit(t, a, "root")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	a.team.mu.Lock()
	var done <-chan struct{}
	for _, job := range a.team.jobs {
		done = job.done
	}
	a.team.mu.Unlock()
	if done == nil {
		t.Fatal("expected a detached job")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if out := a.Submit(ctx, Message{Text: "next"}, false); out.Status != "interrupted" {
		t.Fatal(out)
	}
	if w := a.Workers()[0]; w["status"] != "stopped" {
		t.Errorf("worker still %s after interrupt", w["status"])
	}
	select {
	case <-done:
	default:
		t.Error("detached job was not joined")
	}
	if prompts := a.Session.Prompts(); len(prompts) != 1 || prompts[0] != "root" {
		t.Errorf("unexpected prompt history: %v", prompts)
	}
}

func TestActorJobDoesNotInterruptNextCommand(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(0); err != nil {
		t.Fatal(err)
	}
	var jobs int
	a.Notify = func(k string, d Item) {
		if k == "job_start" {
			jobs++
		}
	}
	teamProvider(t, a, func(ctx context.Context, req Item, task string, out map[string]string) []Item {
		if out["one"] == "" {
			return []Item{agentCall("bash", "one", Item{"command": "printf 'ONE%s' JOB", "background": true})}
		}
		if out["two"] == "" {
			if !strings.Contains(obj.Compact(req["input"]), "ONEJOB") {
				if a.waitEvent(ctx, Item{"timeout_s": 2}) != "input available" {
					t.Error("missed job notification")
				}
			} else {
				a.enqueue(QueuedInput{Message: Message{Text: "[job] already done"}, mail: &agentMail{job: true}})
			}
			return []Item{call("two", "echo synchronous")}
		}
		if !strings.Contains(out["two"], "synchronous") || strings.Count(obj.Compact(req["input"]), "ONEJOB") != 1 {
			t.Error("unexpected handoff", out["two"])
		}
		return []Item{say("ok")}
	})
	submit(t, a, "start")
	a.Drain(t.Context())
	if jobs != 1 {
		t.Fatalf("one background job resulted in %d handoffs", jobs)
	}
}

func TestStandbyFirstSender(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(2); err != nil {
		t.Fatal(err)
	}
	teamProvider(t, a, func(_ context.Context, _ Item, task string, _ map[string]string) []Item {
		switch task {
		case "root", "first user message", `[agent] {"from":"root","message":"assignment"}`:
		default:
			t.Error("wrong first sender:", task)
		}
		return []Item{say("ok")}
	})
	submit(t, a, "root")
	workers := a.Workers()
	id := workers[0].String("id")
	if !strings.HasPrefix(a.MessageWorker(t.Context(), id, ""), "send_message:") || a.MessageWorker(t.Context(), id, "first user message") != "Started "+id {
		t.Fatal("user activation")
	}
	id = workers[1].String("id")
	if a.send(t.Context(), "root", id, "assignment") != "Started "+id {
		t.Fatal("agent activation")
	}
	a.Drain(t.Context())
	if a.WorkerUsage().Calls != 2 {
		t.Fatal(a.WorkerUsage())
	}
}

func TestActorPreservesBatchDependencies(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := a.Config.Dir
	// Both calls came from one model response. No new generation can
	// receive the message until every call has a paired result.
	a.Notify = func(k string, d Item) {
		if k == "tool_start" && d["id"] == "write" {
			a.Queue(Message{Text: "correction"})
		}
		if k == "tool_start" && d["id"] == "read" && !files.Exists(filepath.Join(dir, "first")) {
			t.Error("dependent read started before write finished")
		}
	}
	teamProvider(t, a, func(_ context.Context, req Item, _ string, res map[string]string) []Item {
		if res["write"] == "" {
			return []Item{call("write", "sleep .1; touch first"), call("read", "test -e first && touch second")}
		}
		if !strings.Contains(obj.Compact(req["input"]), "correction") || strings.Contains(res["write"], "Running job") || len(model.Open(req.Objects("input"))) != 0 {
			t.Error("lost correction or unpaired write")
		}
		return []Item{say("ok")}
	})
	out := a.Submit(ctx, Message{Text: "do it"}, false)
	a.Drain(ctx)
	if !out.OK() || !files.Exists(filepath.Join(dir, "second")) {
		t.Error("dependent output missing")
	}
}

func TestActorToolInventory(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	original := a.modelPrompt()
	if !strings.Contains(original, builtInTools) {
		t.Fatal("wrong default inventory")
	}
	enableLines(t, a, 1)
	if err := a.prepareStandbys(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []*Agent{a, a.team.children[0].worker} {
		req := agent.request()
		for _, tool := range req.Tools {
			if !strings.Contains(req.Prompt, tool.String("name")) {
				t.Fatal(tool["name"])
			}
		}
		if strings.Contains(req.Prompt, builtInTools) {
			t.Fatal("stale inventory")
		}
	}
	a.Config.SystemPromptPath = "custom"
	if a.request().Prompt != original {
		t.Fatal("custom prompt changed")
	}
	a.Config.SystemPromptPath = ""
	const standalonePrompt = "Answer the task using the available tools."
	a.prompt = standalonePrompt
	if a.request().Prompt != standalonePrompt {
		t.Fatal("standalone prompt changed")
	}
}

func TestWaitEventRespectsTaskDeadline(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	a.Session.State.Deadline = time.Now().Add(-time.Second).Unix()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if got := a.waitEvent(ctx, Item{"timeout_s": 86400}); got != "timed out" {
		t.Fatalf("wait continued past task deadline: %s", got)
	}
}

func TestIdleStandbyRefreshesBudget(t *testing.T) {
	a, req := conversation(t, Item{"max_cost_usd": 1}, []Item{say("idle")})
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "root")
	id := a.Workers()[0].String("id")
	lock, err := a.Session.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if got := a.MessageWorker(t.Context(), id, "busy"); !strings.Contains(got, files.ErrBusy.Error()) {
		t.Error(got)
	}
	m := a.Session.State
	m.Known = true
	m.Cost = 1
	err = a.Session.Append("checkpoint", Item{"state": m})
	lock.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := a.MessageWorker(t.Context(), id, "check budget"); got != "Started "+id {
		t.Fatal(got)
	}
	a.Drain(t.Context())
	if len(*req) != 1 || a.Workers()[0]["status"] != "stopped_max_cost" {
		t.Fatal(a.Workers())
	}
	if err := a.Session.Remove(false); err != nil {
		t.Fatal(err)
	}
}
