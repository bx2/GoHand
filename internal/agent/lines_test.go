package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func enableLines(t *testing.T, a *Agent, n int) {
	t.Helper()
	if err := a.EnableActors(n); err != nil {
		t.Fatal(err)
	}
	if err := a.EnablePrivateLines(); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateLineOverlap(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if a.EnablePrivateLines() == nil {
		t.Fatal("implicit opt-in")
	}
	enableLines(t, a, 0)
	started, answered := make(chan struct{}), make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, out map[string]string) []Item {
		input := obj.Compact(req["input"])
		if strings.Contains(req.String("instructions"), "private line with") {
			if !strings.Contains(input, "context-18") || !strings.Contains(input, "question-21") || !strings.Contains(input, "accepted-23") || strings.Contains(input, "not-yet-spoken") || model.Text(req.Objects("input")[len(req.Objects("input"))-1]["content"]) != "question-21" {
				t.Error("bad recipient snapshot", input)
			}
			if req["model"] != a.Config.Model || len(req.Objects("tools")) != len(a.tools) || req["prompt_cache_key"] != a.Session.CacheID {
				t.Error("wrong model, tools or cache id")
			}
			return []Item{say("answer-19")}
		}
		if task == "caller" {
			if out["ask"] == "" {
				select {
				case <-ctx.Done():
					return nil
				case <-started:
				}
				return []Item{agentCall("ask_agent", "ask", Item{"id": "parent", "message": "question-21"}), agentCall("wait_agent", "hear", Item{})}
			}
			if !strings.Contains(out["hear"], "answer-19") || strings.Count(input, "answer-19") != 1 {
				t.Error("answer lost", out)
			}
			if a.activeView(a.Workers()[0].String("id")) == nil {
				t.Error("ordinary caller became unavailable")
			}
			close(answered)
			return []Item{say("caller finished")}
		}
		if out["caller"] == "" {
			return []Item{agentCall("spawn_agent", "caller", Item{"task": "caller", "model": "alternate"}), call("accepted", "echo accepted-23")}
		}
		close(started)
		select {
		case <-ctx.Done():
			return nil
		case <-answered:
		}
		return []Item{say("not-yet-spoken")}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	out := a.Submit(ctx, Message{Text: "context-18"}, false)
	a.Drain(ctx)
	if !out.OK() || ctx.Err() != nil || out.Summary != "not-yet-spoken" || strings.Contains(obj.Compact(a.Items()), "answer-19") || strings.Contains(obj.Compact(a.Items()), "question-21") {
		t.Fatal(out)
	}
	workers := a.Workers()
	if len(workers) != 2 || workers[1]["parent"] != workers[0]["id"] || workers[1]["context"] != "line" || a.Session.State.Calls != 5 || a.WorkerUsage().Calls != 3 {
		t.Fatal(workers, a.Session.State)
	}
	if !slices.ContainsFunc(activityEvents(t, a), func(e Item) bool {
		return e["kind"] == "ask_agent" && e["from"] == workers[0]["id"] && e["to"] == workers[1]["id"] && e["target_id"] == "root"
	}) {
		t.Fatal("missing private line origin and recipient")
	}
	if a.activeView("root") != nil || a.activeView(workers[0].String("id")) != nil || !strings.Contains(a.askAgent(ctx, Item{"id": workers[0]["id"], "message": "later"}), "no active input") {
		t.Fatal("stale view")
	}
	if len(a.Workers()) != 2 {
		t.Fatal("idle target was awakened")
	}
}

func TestPrivateLineAccess(t *testing.T) {
	root, _ := conversation(t, nil)
	defer root.Close()
	enableLines(t, root, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	teamProvider(t, root, func(ctx context.Context, req Item, task string, res map[string]string) []Item {
		close(started)
		select {
		case <-ctx.Done():
			return nil
		case <-release:
			return []Item{say("private-answer")}
		}
	})
	if err := root.prepareStandbys(ctx); err != nil {
		t.Fatal(err)
	}
	caller, peer := root.team.children[0].worker, root.team.children[1].worker
	root.publishView()
	id := spawnedID(t, caller.askAgent(ctx, Item{"id": "root", "message": "private-question"}))
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if workers := root.Workers(); len(workers) != 3 || workers[2]["task"] != "private-question" {
		t.Fatal(workers)
	}
	if !strings.Contains(obj.Compact(caller.directory()), "private-question") {
		t.Fatal("caller lost its line")
	}
	checkDenied := func(observer *Agent) {
		t.Helper()
		if got := observer.agentTool(ctx, "list_agents", Item{}); strings.Contains(got, id) || strings.Contains(got, "private-question") {
			t.Fatal(got)
		}
		if got := observer.stop(ctx, id); got != "stop_agent: unknown worker" {
			t.Fatal(got)
		}
		if reports, err := observer.waitAgents(ctx, []any{id}); err == nil || reports != nil {
			t.Fatal(reports, err)
		}
	}
	for _, observer := range []*Agent{root, peer} {
		checkDenied(observer)
		if got := observer.askAgent(ctx, Item{"id": id, "message": "repeat the question"}); !strings.Contains(got, "no active input") {
			t.Fatal(got)
		}
		if got := observer.agentTool(ctx, "send_message", Item{"id": id, "message": "interrupt"}); got != "send_message: unknown agent" {
			t.Fatal(got)
		}
	}
	close(release)
	reports, err := caller.waitAgents(ctx, []any{id})
	if err != nil || len(reports) != 1 || reports[0]["result"] != "private-answer" {
		t.Fatal(reports, err)
	}
	checkDenied(root)
	checkDenied(peer)
}

func TestPrivateLineStopsAndCloses(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	enableLines(t, a, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	inFlight := make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, req Item, task string, res map[string]string) []Item {
		if strings.Contains(req.String("instructions"), "private line with") {
			close(inFlight)
			<-ctx.Done()
			return nil
		}
		if task == "caller" {
			if res["ask"] == "" {
				return []Item{agentCall("ask_agent", "ask", Item{"id": "root", "message": "question"})}
			}
			if res["stop"] == "" {
				select {
				case <-ctx.Done():
					return nil
				case <-inFlight:
				}
				return []Item{agentCall("stop_agent", "stop", Item{"id": spawnedID(t, res["ask"])})}
			}
			if !strings.Contains(res["stop"], "stopped") {
				t.Error(res)
			}
			return []Item{say("stopped only the branch")}
		}
		if res["worker"] == "" {
			return []Item{agentCall("spawn_agent", "worker", Item{"task": "caller"}), agentCall("wait_agent", "all", Item{})}
		}
		if !strings.Contains(res["all"], "stopped only the branch") {
			t.Error(res)
		}
		return []Item{say("public reply")}
	})
	if out := a.Submit(ctx, Message{Text: "public"}, false); !out.OK() || out.Summary != "public reply" || ctx.Err() != nil {
		t.Fatal(out)
	}
	a.Drain(ctx)
}

// Exercise actual tool routing, not just output parsing. An idle worker calls
// the root after the first visible delta. The public writer is never paused.
func TestLivePrivateLine(t *testing.T) {
	if os.Getenv("GOHAND_LIVE_LINE") != "chatgpt" {
		t.Skip("opt-in; uses ChatGPT plan quota and a disposable shell")
	}
	sample, err := os.ReadFile("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := configLeaves(json.NewDecoder(strings.NewReader(string(sample))), "")
	if err != nil {
		t.Fatal(err)
	}
	b := newReplayBox(t, "")
	if err := os.Mkdir(b.src, 0700); err != nil {
		t.Fatal(err)
	}
	a := b.liveAgent(t, replayToken(t), "autonomous")
	a.Config.MaxTurns = 5
	enableLines(t, a, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	timer := time.Now()
	var first, last, answer, heard int64
	var streamed strings.Builder
	var id string
	a.Notify = func(k string, d Item) {
		ms := time.Since(timer).Milliseconds()
		if k == "text" {
			streamed.WriteString(d.String("delta"))
			if strings.TrimSpace(d.String("delta")) == "" {
				return
			}
			last = ms
			if id == "" {
				first = ms
				id = a.Workers()[0].String("id")
				got := a.MessageWorker(ctx, id, `Please use ask_agent to ask root this private question: "In the sample above, which dotted field sets the monetary cap? Reply with only the dotted field, a space and ticket APRICOT-93." Use wait_agent for the answer and reply to me with only that answer. Don't call any other tool.`)
				if got != "Started "+id {
					t.Error(got)
				}
			}
		}
		if k == "agent_progress" && d["id"] == id && d["activity"] == "Thinking" && answer != 0 && heard == 0 {
			heard = ms
		}
		if k == "agent_progress" && d["activity"] == "ask_agent" {
			t.Logf("asked at %dms", ms)
		}
		if k == "agent_progress" && d["context"] == "line" && d["status"] == "done" {
			answer = ms
		}
	}
	a.items = []Item{model.User(config.Responses, []Item{model.Input("Here is the configuration sample:\n" + string(sample))}), model.Assistant(config.Responses, "I have the sample.")}
	out := a.Submit(ctx, Message{Text: `Return just a JSON array with one object per leaf setting in the above sample, in source order. Descend into nonempty objects, but count nulls, arrays and empty objects as leaf settings. For each object give both the full dotted path and the final key, for example {"path":"defaults.provider","key":"provider"}. No Markdown fences, prose, or tools.`}, false)
	a.Drain(ctx)
	w := a.Workers()
	u := a.Session.State
	t.Logf("first=%dms private=%dms last=%dms calls=%d input=%d cached=%d output=%d", first, answer, last, u.Calls, u.Input, u.Cached, u.Output)
	t.Logf("next caller model step after private completion: %dms", heard)
	if !out.OK() || ctx.Err() != nil || len(w) != 2 || w[0]["id"] != id || w[1]["parent"] != id || w[1]["context"] != "line" || answer <= first || answer >= last {
		t.Errorf("missing overlap: %s (%d workers)", out.Status, len(w))
	}
	for _, text := range []string{out.Summary, streamed.String()} {
		var paths []map[string]string
		if json.Unmarshal([]byte(text), &paths) != nil || len(paths) != len(keys) {
			t.Fatal("invalid public answer")
		}
		for i, k := range keys {
			if len(paths[i]) != 2 || paths[i]["path"] != k || paths[i]["key"] != k[strings.LastIndex(k, ".")+1:] {
				t.Fatalf("wrong public item %d", i)
			}
		}
	}
	for _, j := range w {
		log, err := (session.Session{Path: j.String("session")}).Events()
		if err != nil {
			t.Fatal(err)
		}
		var tools []string
		var ok bool
		for _, e := range log {
			if e["type"] == "tool_call" {
				tools = append(tools, e.String("name"))
			}
			if e["type"] == "finish" {
				ok = strings.TrimSpace(e.String("summary")) == peerAnswer
			}
		}
		t.Logf("%s: %v, correct=%t", j["context"], tools, ok)
		if !ok || j["context"] == "fresh" && !slices.Equal(tools, []string{"ask_agent", "wait_agent"}) {
			t.Error("unexpected private exchange")
		}
	}
	t.Logf("%d exact public fields; the caller received the exact private answer", len(keys))
}

func TestPrivateLineChildCanMessageParent(t *testing.T) {
	root, _ := conversation(t, nil)
	defer root.Close()
	enableLines(t, root, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := root.prepareStandbys(ctx); err != nil {
		t.Fatal(err)
	}
	root.publishView()
	teamProvider(t, root, func(ctx context.Context, req Item, task string, results map[string]string) []Item {
		if task == "child" {
			if results["send"] == "" {
				return []Item{agentCall("send_message", "send", Item{"id": "parent", "message": "clarification"})}
			}
			if !strings.HasPrefix(results["send"], "Message queued") {
				t.Error(results["send"])
			}
			return []Item{say("finished")}
		}
		if results["spawn"] == "" {
			return []Item{agentCall("spawn_agent", "spawn", Item{"task": "child"}), agentCall("wait_agent", "wait", Item{})}
		}
		if !strings.Contains(obj.Compact(req["input"]), "clarification") {
			t.Error("parent missed child message")
		}
		return []Item{say("answered")}
	})
	id := spawnedID(t, root.team.children[0].worker.askAgent(ctx, Item{"id": "root", "message": "question"}))
	root.Drain(ctx)
	if ctx.Err() != nil || len(root.team.children) != 3 {
		t.Fatal(ctx.Err(), root.Workers())
	}
	child := root.team.children[2].worker
	if _, err := child.waitAgents(ctx, []any{id}); err == nil {
		t.Fatal("child gained access to private answer")
	}
}
