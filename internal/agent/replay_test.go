package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

const autonomousPrompt = `You are a Go developer in a disposable copy of GoHand. The working directory contains the project without Git metadata. The Go toolchain and dependencies are available offline, along with Python 3 and standard shell tools, not apply_patch. Network access and files outside the workspace are unavailable. The requested deliverables include focused tests, formatted Go changes and a brief report of the change and verification.`

const replayPrompt = `You are a Go developer working in a disposable copy of GoHand. Implement the assigned change in this working directory. Work independently. Use bash and parallel. Do not delegate unless the latest assignment explicitly allows delegation. Files are already checked out, without Git metadata. Do not use Git, network, external services or files outside this workspace. The Go toolchain and dependencies are available offline. Use focused tests and gofmt. Python 3 and standard shell tools are available, not apply_patch. Minimize redundant reads, use small command outputs. Do not modify unrelated files. Finish with a brief report of the change and verification.`

const replayLimit = 3 * time.Minute

type replayTrial struct {
	task   replayTask
	mode   string
	repeat int
}

// Each task and repetition is one block. Randomize the four steering
// arms once; balance positions across repetitions of the smaller tasks.
func scheduleReplay(tasks []replayTask, repeats int, seed uint64, experiment string) []replayTrial {
	rng := rand.New(rand.NewPCG(seed, 1))
	modes := []string{"single", "fresh", "fork"}
	switch experiment {
	case "autonomous":
		modes = []string{"single", "unified"}
	case "steering":
		modes = []string{"single", "unified", "suggested", "required"}
	}
	rng.Shuffle(len(modes), func(i, j int) { modes[i], modes[j] = modes[j], modes[i] })
	var blocks [][]replayTrial
	for rep := range repeats {
		for i, task := range tasks {
			var block []replayTrial
			for j := range modes {
				block = append(block, replayTrial{task, modes[(i+rep+j)%len(modes)], rep + 1})
			}
			if rep%2 != 0 && len(modes) > 2 {
				slices.Reverse(block)
			}
			blocks = append(blocks, block)
		}
	}
	rng.Shuffle(len(blocks), func(i, j int) { blocks[i], blocks[j] = blocks[j], blocks[i] })
	return slices.Concat(blocks...)
}

func TestReplaySchedule(t *testing.T) {
	tasks := replayTasks(t, "fixed")
	if len(tasks) == 0 {
		t.Fatal("no replay fixtures")
	}
	// Check the pilot block layout independently of future fixture additions.
	tasks = []replayTask{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	positions := map[string][3]int{}
	seen := map[string]bool{}
	for i, trial := range scheduleReplay(tasks, 2, 42, "fixed") {
		k := fmt.Sprint(trial.task.Name, trial.repeat, trial.mode)
		if seen[k] {
			t.Fatal("duplicate", k)
		}
		seen[k] = true
		p := positions[trial.mode]
		p[i%3]++
		positions[trial.mode] = p
	}
	for _, mode := range []string{"single", "fresh", "fork"} {
		if positions[mode] != [3]int{2, 2, 2} {
			t.Fatal(positions)
		}
	}
}

func (trial replayTrial) history(t *testing.T, dir string) []Item {
	t.Helper()
	// Reconstruct a reviewed, solution-free prefix; don't send raw session
	// archives, personal instructions, credentials or other project history.
	var b strings.Builder
	b.WriteString(trial.task.History)
	for _, name := range trial.task.Sources {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "\n\nEarlier inspection of %s:\n%s", name, text)
	}
	return []Item{
		model.User(config.Responses, []Item{model.Input(b.String())}),
		model.Assistant(config.Responses, "I have the earlier requirements and the source context."),
		model.User(config.Responses, []Item{model.Input(trial.task.Request)}),
	}
}

// Observe the first changed source, test or guide file, without counting build
// artifacts or polling inside a model's tool loop.
func replayFiles(dir string) map[string]time.Time {
	out := map[string]time.Time{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && (strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".md")) && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				out[strings.TrimPrefix(path, dir+"/")] = info.ModTime()
			}
		}
		return nil
	})
	return out
}

func watchReplay(dir string, start time.Time) func(Item) {
	before := replayFiles(dir)
	stop, done := make(chan struct{}), make(chan int64, 1)
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				done <- 0
				return
			case <-ticker.C:
			}
			if !maps.Equal(before, replayFiles(dir)) {
				done <- time.Since(start).Milliseconds()
				return
			}
		}
	}()
	return func(row Item) {
		close(stop)
		if ms := <-done; ms > 0 {
			row["first_change_ms"] = ms
		}
		after := replayFiles(dir)
		var files []string
		for k, v := range before {
			if after[k] != v {
				files = append(files, k)
			}
			delete(after, k)
		}
		files = append(files, slices.Collect(maps.Keys(after))...)
		slices.Sort(files)
		row["touched"] = files
	}
}

func (trial replayTrial) run(t *testing.T, b replayBox, token, experiment string) Item {
	t.Helper()
	checkoutReplay(t, b.src, trial.task.Fix+"^")
	a := b.liveAgent(t, token, experiment)
	row := trial.play(t, a, experiment)
	if row["workers_ms"] != nil {
		row["before_review"] = b.grade(t, trial.task, filepath.Join(b.root, "before-review"), true)
	}
	visible := b.grade(t, trial.task, b.src, false)
	hidden := b.grade(t, trial.task, b.src, true)
	row["visible"], row["hidden"] = visible, hidden
	row["success"] = row["status"] == "done" && row["timeout"] == false && visible.Passed && hidden.Passed && row["deviations"] == nil
	return row
}

func (b replayBox) liveAgent(t *testing.T, token, experiment string) *Agent {
	t.Helper()
	b.installShell(t)
	c, err := config.New(b.src, false, nil, Item{
		"model": config.PersistentModel, "auth": "chatgpt", "reasoning_effort": "medium",
		"max_turns": 12, "tool_output_max_chars": 7000, "request_max_retries": 1,
		"stream_max_retries": 1, "unbounded_connection_retries": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Shell = &config.ShellPolicy{Inherit: "none", Set: b.env}
	prompt := replayPrompt
	if experiment != "fixed" {
		prompt = autonomousPrompt
		c.MaxTurns = 24
		if experiment == "steering" {
			c.MaxTurns = 48
		}
	}
	s, err := session.Create(c, false, prompt)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(s, c)
	if err != nil {
		t.Fatal(err)
	}
	a.Terminal = true
	t.Cleanup(a.Close)
	a.Client.Credentials = func(_ context.Context, c config.Config, rejected string) (string, string, error) {
		if c.Base != config.OpenAI || rejected != "" {
			return "", "", fmt.Errorf("invalid replay credentials or endpoint")
		}
		return token, "chatgpt", nil
	}
	return a
}

func (trial replayTrial) play(t *testing.T, a *Agent, experiment string) Item {
	t.Helper()
	c := a.Config
	if trial.mode == "single" {
		a.tools = slices.DeleteFunc(slices.Clone(a.tools), func(tool Item) bool { return tool["name"] != "bash" && tool["name"] != "parallel" })
	}
	history := trial.history(t, c.Dir)
	row := Item{
		"task": trial.task.Name, "fix": trial.task.Fix, "mode": trial.mode, "repeat": trial.repeat,
		"experiment": experiment, "model": c.Model, "effort": c.Effort, "speed": c.Speed(),
		"history_estimate": estimate(history),
	}
	limit := replayLimit
	switch experiment {
	case "autonomous":
		limit = 5 * time.Minute
	case "steering":
		limit = 10 * time.Minute
		row["warmup"] = warmReplay(t, a, history)
		var offered []string
		for _, tool := range a.tools {
			offered = append(offered, tool.String("name"))
		}
		row["offered_tools"] = offered
	}
	row["time_limit_s"], row["max_turns"] = int(limit.Seconds()), c.MaxTurns
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	start := time.Now()
	row["started_utc"] = start.UTC().Format(time.RFC3339)
	finishWatch := watchReplay(c.Dir, start)
	var spans, tools, steps []Item
	a.Notify = func(k string, d Item) {
		ms := time.Since(start).Milliseconds()
		switch k {
		case "agent_progress":
			// One interval per run. Do not retain prompts or activity text.
			if d["status"] != "running" || d["activity"] == "Starting" {
				spans = append(spans, d.Pick("id", "parent", "status", "context").With(Item{"ms": ms}))
				if experiment == "steering" {
					t.Logf("%dms: worker %s %s %s", ms, d.String("id"), d.String("context"), d.String("status"))
				}
			}
		case "model_call", "usage":
			if experiment == "steering" {
				steps = append(steps, Item{"event": k, "ms": ms})
			}
		case "tool_start", "tool_end":
			if experiment == "steering" && k == "tool_start" {
				t.Logf("%dms: parent %s", ms, d.String("name"))
			}
			if row["first_parent_tool_ms"] == nil {
				row["first_parent_tool_ms"] = ms
			}
			tools = append(tools, Item{"event": k, "name": d["name"], "ms": ms})
		}
	}
	var out Outcome
	before := filepath.Join(filepath.Dir(c.Dir), "before-review")
	err := a.withWriter(func() error {
		if experiment != "fixed" {
			// No scripted work allocation, wait or review in either model-led experiment.
			a.items = history[:len(history)-1]
			out = a.submit(ctx, Turn{Message: Message{Text: trial.assignment()}, HeadlessTask: true})
			return nil
		}
		a.items = history
		a.Session.State.Count = len(history)
		assignment := "Implement the request above yourself, including tests and integration. Do not delegate."
		if trial.mode != "single" && experiment == "fixed" {
			// Start the same actual workers with the same briefs, then freeze their
			// output for later grading. No hidden tests or answers enter the review.
			for _, brief := range trial.task.Assignments {
				result := a.spawn(ctx, Item{"task": brief, "context": trial.mode})
				var spawned Item
				if json.Unmarshal([]byte(result), &spawned) != nil || spawned["context"] != trial.mode {
					return fmt.Errorf("spawn: %s", result)
				}
			}
			// Grading requires a stable tree, even if a worker sends mail.
			a.Drain(ctx)
			reports, err := a.waitAgents(ctx, nil)
			if err != nil {
				return err
			}
			row["workers_ms"] = time.Since(start).Milliseconds()
			if err := os.CopyFS(before, os.DirFS(c.Dir)); err != nil {
				return err
			}
			assignment = "Your two subagents have finished. Review and integrate their changes, fix remaining issues and verify the original request. Do not delegate further. Reports:\n" + obj.Compact(reports)
		}
		out = a.submit(ctx, Turn{Message: Message{Text: assignment}, HeadlessTask: true})
		return nil
	})
	row["parent_ms"] = time.Since(start).Milliseconds()
	a.Drain(ctx)
	row["elapsed_ms"] = time.Since(start).Milliseconds()
	row["parent_tools"] = tools
	if experiment == "steering" {
		row["parent_steps"] = steps
		// Read journals only after draining. Store tool names, not arguments.
		var workerTools []Item
		for _, w := range a.Workers() {
			events, err := (session.Session{Path: w.String("session")}).Events()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range events {
				if e["type"] == "tool_call" {
					workerTools = append(workerTools, Item{"id": w.String("id"), "name": e.String("name")})
				}
			}
		}
		row["worker_tools"] = workerTools
	}
	finishWatch(row)
	if err != nil {
		t.Fatal(err)
	}
	row["status"], row["timeout"] = out.Status, ctx.Err() != nil
	row["usage"], row["context"], row["agents"] = a.Session.State.UsageFields(), a.Session.State.Context, spans
	events, err := a.Session.Events()
	if err != nil {
		t.Fatal(err)
	}
	var calls []Item
	var unexpected []string
	for _, ev := range events {
		if ev["type"] != "model_call" {
			continue
		}
		calls = append(calls, ev.Without("type", "timestamp", "worker_delta"))
		if ev["model"] != c.Model || ev.String("reasoning_effort") != "" && ev["reasoning_effort"] != c.Effort {
			if experiment != "fixed" && trial.mode != "single" && ev.String("agent_id") != "" {
				row["worker_override"] = true
			} else {
				unexpected = append(unexpected, "model or effort override")
			}
		}
	}
	if experiment == "fixed" || trial.mode == "single" {
		expected := len(trial.task.Assignments)
		if trial.mode == "single" {
			expected = 0
		}
		var got int
		for _, span := range spans {
			if span["status"] != "running" {
				got++
			}
		}
		if got != expected {
			unexpected = append(unexpected, "wrong worker count")
		}
	}
	if len(unexpected) > 0 {
		row["deviations"] = unexpected
	}
	row["calls"] = calls
	if len(calls) != a.Session.State.Calls {
		t.Fatalf("usage mismatch: %d != %d", len(calls), a.Session.State.Calls)
	}
	return row
}

func replayToken(t *testing.T) string {
	t.Helper()
	cfg, err := config.New(".", false, nil, Item{"model": config.PersistentModel, "auth": "chatgpt"})
	if err != nil {
		t.Fatal(err)
	}
	token, kind, err := auth.Token(t.Context(), cfg, "")
	if err != nil || kind != "chatgpt" || token == "" {
		t.Fatalf("ChatGPT sign-in required: %v", err)
	}
	return token
}

func TestReplayAgents(t *testing.T) {
	if os.Getenv("GOHAND_REPLAY") != "chatgpt" {
		t.Skip("explicit opt-in only: uses a ChatGPT subscription and runs agent-generated commands")
	}
	experiment := os.Getenv("GOHAND_REPLAY_EXPERIMENT")
	if experiment == "" {
		experiment = "fixed"
	}
	if experiment != "fixed" && experiment != "autonomous" && experiment != "steering" {
		t.Fatal("unknown experiment")
	}
	dest := os.Getenv("GOHAND_REPLAY_OUT")
	if !filepath.IsAbs(dest) {
		t.Fatal("set GOHAND_REPLAY_OUT to a new absolute file name")
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tasks, repeats := replayTasks(t, experiment), 2
	if experiment == "steering" {
		repeats = 1
	}
	warm := replayPreflight(t, tasks)
	for i, trial := range scheduleReplay(tasks, repeats, 42, experiment) {
		token := replayToken(t)
		name := fmt.Sprintf("%02d-%s-%s-%d", i+1, trial.task.Name, trial.mode, trial.repeat)
		if !t.Run(name, func(t *testing.T) {
			row := trial.run(t, newReplayBox(t, warm), token, experiment)
			if err := json.NewEncoder(f).Encode(row); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %v, %vms, success=%v, worker events=%d, calls=%d", name, row["status"], row["elapsed_ms"], row["success"], len(row.Objects("agents")), len(row.Objects("calls")))
			if row["deviations"] != nil {
				t.Fatalf("unexpected replay configuration: %v", row["deviations"])
			}
			if row["status"] == "stopped_usage_limit" || row["status"] == "error" {
				t.Fatal("provider or runner error; stopping pilot")
			}
		}) {
			break
		}
	}
}

// Exercise the real child lifecycle and logged usage without credentials,
// paid calls, or the platform-specific shell and historical fixtures.
func TestReplayStrategies(t *testing.T) {
	for _, tc := range []struct {
		mode, experiment, actual string
		calls                    int
	}{
		{"single", "fixed", "", 1},
		{"fresh", "fixed", "fresh", 3},
		{"fork", "fixed", "fork", 3},
		{"single", "autonomous", "", 1},
		{"unified", "autonomous", "", 1},
		{"unified", "autonomous", "fork", 3},
		{"unified", "autonomous", "fresh", 3},
	} {
		t.Run(tc.mode+"-"+tc.experiment+"-"+tc.actual, func(t *testing.T) {
			a, _ := conversation(t, nil)
			task := replayTask{Request: "implement feature", History: "original decision", Assignments: []string{"work on tests", "work on code"}}
			trial := replayTrial{mode: tc.mode, task: task, repeat: 1}
			teamProvider(t, a, func(_ context.Context, req Item, first string, results map[string]string) []Item {
				items := req.Objects("input")
				last := model.Text(items[len(items)-1]["content"])
				has := func(tool string) bool {
					return slices.ContainsFunc(req.Objects("tools"), func(v Item) bool { return v["name"] == tool })
				}
				if !has("parallel") || !has("bash") || (tc.mode == "single") == has("spawn_agent") {
					t.Errorf("wrong tools for %s", tc.mode)
				}
				if strings.HasSuffix(last, "work on tests") || strings.HasSuffix(last, "work on code") {
					if (first == task.History) != (tc.actual == "fork") {
						t.Errorf("history not as requested: %s %s", tc.actual, first)
					}
					return []Item{say("report")}
				}
				if first != task.History {
					t.Errorf("missing history: %q", first)
				}
				if tc.experiment == "autonomous" && results["join"] == "" && (last != task.Request || len(items) != 3) {
					t.Errorf("unexpected autonomous instructions: %q", last)
				}
				if tc.experiment == "autonomous" && tc.actual != "" && results["join"] == "" {
					return []Item{agentCall("spawn_agent", "a", Item{"task": task.Assignments[0], "context": tc.actual}), agentCall("wait_agent", "join", Item{})}
				}
				if tc.experiment == "fixed" && tc.mode != "single" && strings.Count(last, `"result":"report"`) != 2 {
					t.Error("missing reports")
				}
				return []Item{say("reviewed")}
			})
			row := trial.play(t, a, tc.experiment)
			if row["status"] != "done" || row.Get("usage").Int("model_calls") != tc.calls || row["deviations"] != nil {
				t.Fatal(row)
			}
		})
	}
}

func TestAutonomousReplaySchedule(t *testing.T) {
	tasks := []replayTask{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	runs := scheduleReplay(tasks, 2, 42, "autonomous")
	if len(runs) != 12 {
		t.Fatal(len(runs))
	}
	first := map[string]string{}
	for i := 0; i < len(runs); i += 2 {
		a, b := runs[i], runs[i+1]
		if a.task.Name != b.task.Name || a.repeat != b.repeat || a.mode == b.mode || first[a.task.Name] == a.mode {
			t.Fatal(runs)
		}
		first[a.task.Name] = a.mode
	}
}
