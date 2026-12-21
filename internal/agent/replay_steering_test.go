package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
)

// Only the last user message changes between the three tool-enabled arms.
// This experiment must not alter production prompts or worker assignments.
func (trial replayTrial) assignment() string {
	text := strings.TrimSpace(trial.task.Request + " " + trial.task.Criteria)
	switch trial.mode {
	case "suggested":
		text += "\n\nFor the main conversation only: consider using subagents if they would help."
	case "required":
		text += "\n\nFor the main conversation only: use at least one subagent for part of this task."
	}
	return text
}

// Prime the same prior exchange, with a unique cache key for each attempt.
// Never run a tool or put generated warm-up text into the scored history.
// A separate client excludes socket reuse and makes actual cache reads visible.
func warmReplay(t *testing.T, a *Agent, history []Item) Item {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cl := model.NewClient()
	defer cl.Close()
	cl.Credentials = a.Client.Credentials
	cl.HTTP = a.Client.HTTP
	r := a.request()
	r.Items = []Item{history[0], model.User(a.Config.Provider, []Item{model.Input("This is prior context. Just acknowledge by replying READY. Do not start work or call tools.")})}
	start := time.Now()
	out, err := cl.Do(ctx, r)
	if err != nil {
		t.Fatal("priming history:", err)
	}
	if out.Status != "completed" || out.Refused || len(out.Calls) != 0 || len(out.Earlier) != 0 || out.Usage.Int("input_tokens") == 0 {
		t.Fatal("unexpected warm-up response")
	}
	return Item{
		"input_tokens": out.Usage.Int("input_tokens"), "cached_tokens": out.Usage.Get("input_tokens_details").Int("cached_tokens"),
		"output_tokens": out.Usage.Int("output_tokens"), "elapsed_ms": time.Since(start).Milliseconds(),
	}
}

func TestReplaySteering(t *testing.T) {
	tasks := replayTasks(t, "steering")
	trials := scheduleReplay(tasks, 1, 42, "steering")
	seen := map[string]bool{}
	for _, trial := range trials {
		if seen[trial.mode] {
			t.Fatal("duplicate", trial.mode)
		}
		seen[trial.mode] = true
		t.Run(trial.mode, func(t *testing.T) {
			// Supply a tiny history without needing a checkout or credentials.
			trial.task.Sources = nil
			a, _ := conversation(t, nil)
			defer a.Close()
			a.Terminal = true
			a.prompt = autonomousPrompt
			a.Config.MaxTurns = 48
			var calls int
			teamProvider(t, a, func(_ context.Context, req Item, first string, results map[string]string) []Item {
				calls++
				has := slices.ContainsFunc(req.Objects("tools"), func(tool Item) bool { return tool["name"] == "spawn_agent" })
				if has != (trial.mode != "single") || first != trial.task.History || req["instructions"] != autonomousPrompt {
					t.Error("unexpected prompt or tools")
				}
				items := req.Objects("input")
				last := model.Text(items[len(items)-1]["content"])
				if calls == 1 {
					if !strings.Contains(last, "READY") {
						t.Error("no warm-up")
					}
					return []Item{say("not part of scored history")}
				}
				if calls != 2 || len(items) != 3 || last != trial.assignment() || !strings.Contains(last, trial.task.Criteria) {
					t.Error("unexpected live input")
				}
				if (trial.mode == "suggested") != strings.Contains(last, "consider using subagents") || (trial.mode == "required") != strings.Contains(last, "use at least one subagent") {
					t.Error("hint leaked")
				}
				// Even the required arm must record noncompliance, not inject a worker.
				return []Item{say("complete")}
			})
			row := trial.play(t, a, "steering")
			if calls != 2 || row.Get("warmup").Int("input_tokens") != 100 || len(row.Objects("calls")) != 1 || len(row.Objects("agents")) != 0 || row["status"] != "done" {
				t.Fatal(row)
			}
		})
	}
	if len(seen) != 4 || !seen["single"] || !seen["unified"] || !seen["suggested"] || !seen["required"] {
		t.Fatal(seen)
	}
}
