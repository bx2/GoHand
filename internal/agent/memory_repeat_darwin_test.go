package agent

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func repeatPlan() []memoryTrial {
	var plan []memoryTrial
	for n := range 9 {
		for pos := range 3 {
			mode := []string{"raw", "inline", "dream"}[(pos+n)%3]
			source := "practice2-solo-none"
			if mode == "dream" {
				source = "dream-solo-dream"
			}
			plan = append(plan, memoryTrial{fmt.Sprintf("recall-sim%d", n+1), "solo", mode, source})
		}
	}
	return plan
}

// Synthetic audits vary counts and coverage. None use candidate answers or patch data.
func repeatTasks(t *testing.T) map[string]memoryTask {
	t.Helper()
	rng := rand.New(rand.NewPCG(47, 1))
	tasks := map[string]memoryTask{}
	for n := range 9 {
		var calls, events, workers []Item
		update := 3500 + rng.IntN(900)
		delivered := update + 1 + rng.IntN(2500)
		ack := delivered + 1200 + rng.IntN(4300)
		marks := Item{"baseline": update - 1000, "update": update, "delivered": delivered, "ack": ack, "receipt": update + 19000, "reply": 207000, "settled": 207000}
		addCall := func(id string) {
			cached := rng.IntN(24000)
			c := Item{"model": "gpt-6.3-astra", "reasoning_effort": "medium", "attempts": 1, "cached_tokens": cached, "input_tokens": cached + 55 + rng.IntN(2800), "output_tokens": 60 + rng.IntN(500), "duration_ms": 800 + rng.IntN(3200)}
			if id != "root" {
				c["agent_id"] = id
			}
			calls = append(calls, c)
		}
		event := func(at int, kind string, fields Item) {
			events = append(events, Item{"ms": at, "kind": kind}.With(fields))
		}
		event(delivered, "delivered", Item{"steered": false})
		for i := range 1 + n%4 {
			id := fmt.Sprintf("worker%d", i+1)
			begin := 8000 + rng.IntN(96000)
			end := begin + 37000 + rng.IntN(56000)
			event(begin, "agent_progress", Item{"agent": id, "status": "running", "context": "fresh"})
			event(end, "agent_progress", Item{"agent": id, "status": "done", "context": "fresh"})
			var tools []string
			for range 6 + rng.IntN(9) {
				addCall(id)
				name := "bash"
				if rng.IntN(4) == 0 {
					name = "send_message"
				}
				tools = append(tools, name)
			}
			addCall(id)
			workers = append(workers, Item{"id": id, "parent": "root", "status": "done", "tools": tools})
		}
		if n%2 == 0 {
			workers = append(workers, Item{"id": "spare", "status": "idle", "standby": true, "parent": "root", "tools": nil})
		}
		for i := range 32 {
			start := 1000 + i*6200 + rng.IntN(600)
			name := "bash"
			job := i%4 == 0
			background := job && rng.IntN(3) == 0
			if !job && i%5 == 1 {
				name = "send_message"
			}
			addCall("root")
			event(start, "model_call", nil)
			event(start+4100, "usage", nil)
			event(start+4101, "tool_start", Item{"name": name, "background": background})
			if job {
				id := fmt.Sprintf("job%d", 1+i/4)
				event(start+4102, "job_start", Item{"job": id, "agent": "root", "background": background})
				event(min(206999, start+9000+rng.IntN(32000)), "job_end", Item{"job": id, "agent": "root", "background": background})
			}
			event(start+4500, "tool_end", Item{"name": name})
		}
		slices.SortStableFunc(events, func(a, b Item) int { return cmp.Compare(a.Int("ms"), b.Int("ms")) })
		payload, err := json.Marshal(Item{"calls": calls, "events": events, "marks": marks, "workers": workers})
		mustStudy(t, err)
		var trace Item
		mustStudy(t, json.Unmarshal(payload, &trace))
		id := fmt.Sprintf("recall-sim%d", n+1)
		tasks[id] = memoryTask{id, recallRequest, payload, scoreTrace(t, trace, false)}
	}
	return tasks
}

func TestMemoryRepeat(t *testing.T) {
	mode := os.Getenv("GOHAND_MEMORY_REPEAT")
	if mode != "check" && mode != "chatgpt" {
		t.Skip("opt-in repeated-use comparison")
	}
	if !t.Run("isolation", studyCheck) {
		t.FailNow()
	}
	plan := repeatPlan()
	src := recallInputs(t, os.Getenv("GOHAND_MEMORY_SOURCE"), plan)
	recall := os.Getenv("GOHAND_MEMORY_RECALL_FILE")
	if recall == "" {
		recall = filepath.Join("testdata/memory", "recall.jsonl")
	}
	original := memoryRows(t, recall)
	for _, r := range plan[:3] {
		row := original["recall1-solo-"+r.memory]
		prior, request := src[r.source], recallRequest
		if row["source"] != r.source {
			t.Fatal("wrong recall source", r.id())
		}
		if r.memory != "dream" && digest(prior.Sessions) != row["practice_hash"] {
			t.Fatal("different practice sessions")
		}
		switch r.memory {
		case "raw":
			prior.Notes = rawHistory(prior)
		case "inline":
			request = recallPrefix(t, r, prior.Sessions) + request
			prior.Notes = memoryNotes{}
		}
		if digest(prior.Notes) != row.Get("snapshot")["before"] || digest(request) != row["request_hash"] {
			t.Fatal("changed repeat evidence", r.id())
		}
	}
	runFollowup(t, mode, "repeat.jsonl", plan, src, repeatTasks(t))
}

func TestMemoryRepeatInputs(t *testing.T) {
	tasks, seen, slots := repeatTasks(t), map[string]bool{}, map[string]int{}
	for i, r := range repeatPlan() {
		task := tasks[r.task]
		if seen[r.id()] || len(task.want) != 9 || r.runner() != "solo" || task.request != recallRequest {
			t.Fatal(r)
		}
		slots[fmt.Sprintf("%s-%d", r.memory, i%3)]++
		seen[r.id()] = true
	}
	if len(seen) != 27 || len(slots) != 9 {
		t.Fatal("incomplete schedule")
	}
	for _, n := range slots {
		if n != 3 {
			t.Fatal("unbalanced order")
		}
	}
	active := map[string]bool{}
	for _, q := range tasks {
		key := digest(q.want)
		if active[key] || !strings.HasPrefix(q.name, "recall-sim") {
			t.Fatal("duplicate answer or wrong task")
		}
		active[key] = true
		t.Log(q.name, len(q.trace), digest(q.trace), q.want)
	}
}
