package agent

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestRepeatAnswerKeys(t *testing.T) {
	for _, q := range repeatTasks(t) {
		var x struct {
			Marks struct{ Ack, Update int }
			Calls []struct {
				Agent  string `json:"agent_id"`
				Input  int    `json:"input_tokens"`
				Cached int    `json:"cached_tokens"`
			}
			Events []struct {
				Kind, Name, Status, Agent, Job string
				Ms                             int
				Background                     bool
			}
			Workers []struct{ Tools []string }
		}
		mustStudy(t, json.Unmarshal(q.trace, &x))
		want := map[string]int{"active": 0, "peak": 0, "worker_ms": 0, "job_ms": 0, "both_ms": 0, "messages": 0, "handoffs": 0, "worker_input": 0, "ack_ms": x.Marks.Ack - x.Marks.Update}
		for _, c := range x.Calls {
			if c.Agent != "" {
				want["worker_input"] += c.Input - c.Cached
			}
		}
		for _, w := range x.Workers {
			for _, tool := range w.Tools {
				if tool == "send_message" {
					want["messages"]++
				}
			}
		}
		w, j := make([]byte, 207001), make([]byte, 207001)
		open := map[string]int{}
		for _, e := range x.Events {
			if e.Kind == "tool_start" && e.Name == "send_message" {
				want["messages"]++
			}
			var id string
			var coverage []byte
			switch e.Kind {
			case "agent_progress":
				if e.Status == "running" {
					open[e.Agent] = e.Ms
					want["active"]++
					continue
				}
				id, coverage = e.Agent, w
			case "job_start":
				open[e.Job] = e.Ms
				if !e.Background {
					want["handoffs"]++
				}
				continue
			case "job_end":
				id, coverage = e.Job, j
			default:
				continue
			}
			start, ok := open[id]
			if !ok || start >= e.Ms {
				t.Fatal(q.name, id)
			}
			for ms := start; ms < e.Ms; ms++ {
				coverage[ms]++
			}
			delete(open, id)
		}
		for ms, count := range w {
			if count > 0 {
				want["worker_ms"]++
				want["peak"] = max(want["peak"], int(count))
			}
			if j[ms] > 0 {
				want["job_ms"]++
				if count > 0 {
					want["both_ms"]++
				}
			}
		}
		if len(open) != 0 || !maps.Equal(want, q.want) {
			t.Fatal(q.name, want, q.want)
		}
	}
}

func TestSavedMemoryRepeatInputs(t *testing.T) {
	tasks := repeatTasks(t)
	records := savedMemoryRows(t, "repeat")
	for _, r := range repeatPlan() {
		if records[r.id()]["trace_hash"] != digest(tasks[r.task].trace) {
			t.Fatal("mismatched synthetic trace", r.id())
		}
	}
}
