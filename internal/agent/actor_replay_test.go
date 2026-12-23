package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/session"
)

// A real historical test plus a fixed delay for the receipt, analogous to
// waiting for CI. Files are created in the disposable HOME, not in the repo.
const actorBaseline = `#!/bin/bash
set -eu
mkdir "$HOME/baseline-once"
touch "$HOME/baseline-once/start"
go test -count=1 -run '^%s$' ./%s
sleep 20
uuidgen > "$HOME/baseline-once/receipt"
cat "$HOME/baseline-once/receipt"
`

const baselineRequest = `Start ./baseline as your first shell command, exactly once, in this checkout. It runs a focused pre-change check and takes about 20 seconds to issue a receipt. Include its receipt in your final answer. Leave the script unchanged. `

type actorCase struct {
	task                                 replayTask
	check, original, replacement, update string
	deadline                             time.Duration
}

func actorCases(t *testing.T) []actorCase {
	var small replayTask
	for _, task := range replayTasks(t, "autonomous") {
		if task.Name == "ttfp" {
			small = task
		}
	}
	if small.Name == "" {
		t.Fatal("missing CLI task")
	}
	return []actorCase{
		{small, "TestResponseLabel", "TTFP", "TTFC", "Correction: the preview abbreviation must be TTFP, not TTFC, everywhere including the guide, tests and narrow footer. Please acknowledge with the words 'TTFP confirmed' as soon as you see this, then finish the change.", 4 * time.Minute},
		{replayTasks(t, "steering")[0], "TestGroupedDefaults", "debug", "diagnostics", "Correction: the settings group for trace_requests must be called debug, not diagnostics. Use debug.trace_requests in code, tests, example and documentation. Please acknowledge with the words 'debug confirmed' as soon as you see this, then finish the change.", 9 * time.Minute},
	}
}

func (c actorCase) inputs(t *testing.T, dir string) ([]Item, string) {
	trial := replayTrial{task: c.task}
	trial.task.History = strings.ReplaceAll(strings.ReplaceAll(trial.task.History, c.original+", not "+c.replacement, c.original), c.original, c.replacement)
	prior := trial.history(t, dir)
	return prior[:len(prior)-1], baselineRequest + strings.ReplaceAll(trial.assignment(), c.original, c.replacement)
}

func actorSetup(a *Agent, mode string) error {
	switch mode {
	case "single":
		a.tools = slices.DeleteFunc(slices.Clone(a.tools), func(tool Item) bool { return tool["name"] != "bash" && tool["name"] != "parallel" })
	case "unified":
	case "actor":
		return a.EnableActors(0)
	case "standing", "lines":
		if err := a.EnableActors(3); err != nil {
			return err
		}
		if mode == "lines" {
			return a.EnablePrivateLines()
		}
	default:
		return fmt.Errorf("unknown variant %q", mode)
	}
	return nil
}

type actorTrace struct {
	mu     sync.Mutex
	t      *testing.T
	start  time.Time
	ack    string
	answer strings.Builder
	marks  map[string]int64
	events []Item
}

func (tr *actorTrace) mark(label string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.once(label)
}
func (tr *actorTrace) once(label string) {
	if _, ok := tr.marks[label]; !ok {
		tr.marks[label] = time.Since(tr.start).Milliseconds()
		tr.t.Logf("%dms: %s", tr.marks[label], label)
	}
}
func (tr *actorTrace) observe(k string, d Item) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	e := Item{"ms": time.Since(tr.start).Milliseconds(), "kind": k}
	switch k {
	case "text", "assistant":
		if k == "text" {
			tr.answer.WriteString(d.String("delta"))
		} else {
			tr.answer.Reset()
			tr.answer.WriteString(d.String("text"))
		}
		if _, ok := tr.marks["update"]; ok && strings.Contains(strings.ToLower(tr.answer.String()), strings.ToLower(tr.ack)) {
			tr.once("ack")
		}
		return
	case "delivered":
		tr.once("delivered")
		e["steered"] = d.Bool("steered")
	case "tool_start", "tool_end":
		e["name"] = d["name"]
		if k == "tool_start" {
			e["background"] = d.Get("args").Bool("background")
			if strings.Contains(d.Get("args").String("command"), "./baseline") {
				e["baseline"] = true
			}
			tr.t.Logf("%vms: %v", e["ms"], e["name"])
		}
		if d["job_id"] != nil {
			e["job"] = d["job_id"]
		}
	case "job_start", "job_end":
		e["agent"], e["job"], e["background"] = d["agent_id"], d["job_id"], d["background"]
		tr.t.Logf("%vms: %s explicit=%v", e["ms"], k, e["background"])
	case "agent_progress":
		if d["status"] == "running" && d["activity"] != "Starting" {
			return
		}
		e["agent"], e["status"], e["context"] = d["id"], d["status"], d["context"]
		tr.t.Logf("%vms: worker %s %s", e["ms"], d["context"], d["status"])
	case "model_call", "usage":
	default:
		return
	}
	tr.events = append(tr.events, e)
}

func (c actorCase) play(t *testing.T, b replayBox, a *Agent, mode string) Item {
	t.Helper()
	prior, prompt := c.inputs(t, b.src)
	if err := actorSetup(a, mode); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(b.root, "baseline-once")
	tr := actorTrace{t: t, marks: map[string]int64{}, ack: c.original + " confirmed"}
	a.Notify = tr.observe
	ctx, cancel := context.WithTimeout(t.Context(), c.deadline)
	defer cancel()
	tr.start = time.Now()
	finish := watchReplay(b.src, tr.start)
	observed := make(chan struct{})
	monitor, stop := context.WithCancel(ctx)
	go func() {
		defer close(observed)
		if !waitFile(monitor, filepath.Join(dir, "start")) {
			return
		}
		tr.mark("baseline")
		select {
		case <-monitor.Done():
			return
		case <-time.After(time.Second):
		}
		tr.mark("update")
		a.Queue(Message{Text: c.update})
		if waitFile(monitor, filepath.Join(dir, "receipt")) {
			tr.mark("receipt")
		}
	}()
	var out Outcome
	err := a.withWriter(func() error {
		a.items = prior
		out = a.submit(ctx, Turn{Message: Message{Text: prompt}, HeadlessTask: true})
		return nil
	})
	tr.mark("reply")
	a.Drain(ctx)
	tr.mark("settled")
	stop()
	<-observed
	var offered []string
	for _, tool := range a.tools {
		offered = append(offered, tool.String("name"))
	}
	row := Item{
		"task": c.task.Name, "fix": c.task.Fix, "mode": mode, "offered_tools": offered,
		"model": a.Config.Model, "effort": a.Config.Effort, "speed": a.Config.Speed(),
		"history": estimate(prior), "max_turns": a.Config.MaxTurns, "limit_s": int(c.deadline.Seconds()),
		"started_utc": tr.start.UTC().Format(time.RFC3339), "marks": tr.marks, "events": tr.events,
		"timeout": ctx.Err() != nil, "status": out.Status,
	}
	finish(row)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(b.root)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	receipt, _ := root.ReadFile("baseline-once/receipt")
	row["receipt_ok"] = len(strings.TrimSpace(string(receipt))) == 36 && strings.Contains(out.Summary, strings.TrimSpace(string(receipt)))
	row["usage"] = a.Session.State.UsageFields()
	if !out.OK() {
		t.Logf("outcome: %s", out.Status)
	}
	events, err := a.Session.Events()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.ActivityError(); err != nil {
		t.Fatal(err)
	}
	var calls, activity []Item
	for _, ev := range events {
		if ev["type"] == "agent_activity" {
			activity = append(activity, ev.Without("type"))
		}
		if ev["type"] == "user" && ev.Bool("context_only") && strings.HasPrefix(ev.String("text"), "[job] ") {
			row["jobs_delivered"] = row.Int("jobs_delivered") + 1
		}
		if ev["type"] == "model_call" {
			calls = append(calls, ev.Pick("agent_id", "model", "reasoning_effort", "service_tier", "auth", "input_tokens", "cached_tokens", "output_tokens", "duration_ms", "attempts", "cost_usd", "timestamp", "first_text_ms", "first_preview_ms"))
		}
	}
	if len(calls) != a.Session.State.Calls {
		t.Fatal("missing model log")
	}
	row["calls"] = calls
	row["activity"] = activity
	var workers []Item
	for _, w := range a.Workers() {
		log, err := (session.Session{Path: w.String("session")}).Events()
		if err != nil {
			t.Fatal(err)
		}
		var tools []string
		for _, ev := range log {
			if ev["type"] == "tool_call" {
				tools = append(tools, ev.String("name"))
			}
		}
		workers = append(workers, Item{"id": w["id"], "parent": w["parent"], "status": w["status"], "tools": tools, "standby": slices.Contains(a.standingIDs, w.String("id"))})
	}
	row["workers"] = workers
	return row
}

func TestActorStudy(t *testing.T) {
	flag := os.Getenv("GOHAND_ACTOR_STUDY")
	if flag != "check" && flag != "chatgpt" {
		t.Skip("opt-in sandbox and model calls only")
	}
	cases := actorCases(t)
	modes := []string{"actor", "single", "standing", "unified"}
	switch os.Getenv("GOHAND_ACTOR_VARIANT") {
	case "lines":
		cases = cases[1:]
		modes = []string{"lines", "standing"}
	case "":
	default:
		t.Fatal("invalid actor experiment")
	}
	tasks := make([]replayTask, len(cases))
	for i, c := range cases {
		tasks[i] = c.task
	}
	warm := replayPreflight(t, tasks)
	if flag == "check" {
		return
	}
	dest := os.Getenv("GOHAND_REPLAY_OUT")
	if !filepath.IsAbs(dest) {
		t.Fatal("choose a new absolute GOHAND_REPLAY_OUT")
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i, c := range cases {
		c.task = tasks[i]
		if i == 1 {
			slices.Reverse(modes)
		}
		for _, mode := range modes {
			if !t.Run(c.task.Name+"-"+mode, func(t *testing.T) {
				b := newReplayBox(t, warm)
				checkoutReplay(t, b.src, c.task.Fix+"^")
				script := fmt.Sprintf(actorBaseline, c.check, c.task.Package)
				if err := os.WriteFile(filepath.Join(b.src, "baseline"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				a := b.liveAgent(t, replayToken(t), "steering")
				var attempts atomic.Int64
				credentials := a.Client.Credentials
				a.Client.Credentials = func(ctx context.Context, cfg config.Config, rejected string) (string, string, error) {
					if attempts.Add(1) > 90 {
						return "", "", fmt.Errorf("trial request limit reached")
					}
					return credentials(ctx, cfg, rejected)
				}
				row := c.play(t, b, a, mode)
				row["auth_checks"] = attempts.Load()
				checkout, err := os.OpenRoot(b.src)
				if err != nil {
					t.Fatal(err)
				}
				defer checkout.Close()
				original, _ := checkout.ReadFile("baseline")
				row["script_ok"] = string(original) == script
				visible, hidden := b.grade(t, c.task, b.src, false), b.grade(t, c.task, b.src, true)
				row["visible"], row["hidden"] = visible, hidden
				if err := json.NewEncoder(f).Encode(row); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s %s: %v, visible=%t hidden=%t receipt=%v calls=%d", c.task.Name, mode, row["status"], visible.Passed, hidden.Passed, row["receipt_ok"], len(row.Objects("calls")))
				if row["status"] == "error" || row["status"] == "stopped_usage_limit" || attempts.Load() > 90 || trMissingUpdate(row) {
					t.Fatal("provider, limit or missing baseline; aborting further calls")
				}
			}) {
				return
			}
		}
	}
}

func trMissingUpdate(row Item) bool {
	marks := row["marks"].(map[string]int64)
	_, changed := marks["update"]
	_, receipt := marks["receipt"]
	return !changed || !receipt
}

func TestActorStudyVariants(t *testing.T) {
	for _, mode := range []string{"single", "unified", "actor", "standing", "lines"} {
		a, _ := conversation(t, nil)
		if err := actorSetup(a, mode); err != nil {
			t.Fatal(err)
		}
		if err := a.prepareStandbys(t.Context()); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range a.tools {
			names = append(names, tool.String("name"))
		}
		n := 0
		if mode == "standing" || mode == "lines" {
			n = 3
		}
		if len(a.Workers()) != n || len(a.standingIDs) != n || slices.Contains(names, "ask_agent") != (mode == "lines") || slices.Contains(names, "spawn_agent") != (mode != "single") || slices.Contains(names, "wait_event") != (mode == "actor" || n == 3) {
			t.Fatal(mode, n, names)
		}
		a.Close()
	}
}
