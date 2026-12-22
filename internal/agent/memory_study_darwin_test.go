package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
)

const memoryLimit = 48

type memoryNotes map[string][]byte

type experience struct {
	shared   memoryNotes
	Notes    memoryNotes `json:"notes"`
	Sessions []Item      `json:"sessions"`
}

type memoryTrial struct {
	task, executor, memory, source string
}

func (r memoryTrial) id() string { return strings.Join([]string{r.task, r.executor, r.memory}, "-") }

func memoryPlan() []memoryTrial {
	rng := rand.New(rand.NewPCG(42, 1))
	var plan []memoryTrial
	for _, task := range []string{"practice1", "practice2", "dream", "transfer", "drift", "ttfp"} {
		var block []memoryTrial
		for _, executor := range []string{"solo", "parallel", "auto", "requested"} {
			for _, m := range []string{"none", "empty", "notes", "dream", "both"} {
				p := memoryTrial{task, executor, m, ""}
				source := func(phase, mode string) string { return (memoryTrial{phase, executor, mode, ""}).id() }
				switch task {
				case "practice1":
					if m != "none" && m != "empty" {
						continue
					}
				case "practice2":
					if m == "dream" || m == "both" {
						continue
					}
					if m == "notes" {
						p.source = source("practice1", "empty")
					} else {
						p.source = source("practice1", m)
					}
				case "dream":
					switch m {
					case "dream":
						p.source = source("practice2", "none")
					case "both":
						p.source = source("practice2", "notes")
					default:
						continue
					}
				default:
					switch m {
					case "notes":
						p.source = source("practice2", m)
					case "dream", "both":
						p.source = source("dream", m)
					}
				}
				block = append(block, p)
			}
		}
		rng.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		if task == "practice1" {
			i := slices.IndexFunc(block, func(r memoryTrial) bool { return r.executor == "solo" && r.memory == "none" })
			block[0], block[i] = block[i], block[0]
		}
		plan = append(plan, block...)
	}
	return plan
}

func (r memoryTrial) practice() bool { return strings.HasPrefix(r.task, "practice") }
func (r memoryTrial) runner() string {
	if r.task == "dream" {
		return "solo"
	}
	return r.executor
}
func (r memoryTrial) seed(prev experience) memoryNotes {
	if r.memory == "none" || r.memory == "empty" || r.memory == "inline" {
		return nil
	}
	return prev.Notes
}

func mustStudy(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func digest(v any) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(obj.Compact(v)))) }

// Only the contents of a writable copy survive a session. Do not copy links,
// devices, pending commands, or anything else from the working directory.
func plantNotes(t *testing.T, b replayBox, seed memoryNotes) {
	t.Helper()
	path := filepath.Join(b.root, "memory")
	b.env["GOHAND_MEMORY"] = path
	plantFolder(t, path, seed)
}

func plantFolder(t *testing.T, path string, seed memoryNotes) {
	t.Helper()
	mustStudy(t, os.Mkdir(path, 0700))
	root, err := os.OpenRoot(path)
	mustStudy(t, err)
	defer root.Close()
	for name, data := range seed {
		mustStudy(t, root.MkdirAll(filepath.Dir(name), 0700))
		mustStudy(t, root.WriteFile(name, data, 0600))
		mustStudy(t, root.Chtimes(name, time.Unix(1, 0), time.Now()))
	}
}

func harvestNotes(t *testing.T, b replayBox, seed memoryNotes) (memoryNotes, Item) {
	t.Helper()
	folder := ""
	if b.env["GOHAND_EPISODE"] != nil {
		folder = "episode"
	} else if b.env["GOHAND_MEMORY"] != nil {
		folder = "memory"
	}
	return harvestFolder(t, b, folder, seed)
}

func harvestFolder(t *testing.T, b replayBox, folder string, seed memoryNotes) (memoryNotes, Item) {
	t.Helper()
	notes := memoryNotes{}
	before, after, touched, retained := 0, 0, 0, 0
	for _, data := range seed {
		before += len(data)
	}
	if folder != "" {
		box, err := os.OpenRoot(b.root)
		mustStudy(t, err)
		defer box.Close()
		stat, err := box.Lstat(folder)
		mustStudy(t, err)
		if !stat.IsDir() {
			t.Fatal("memory directory replaced")
		}
		root, err := box.OpenRoot(folder)
		mustStudy(t, err)
		defer root.Close()
		mustStudy(t, fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > 16<<20 || after+int(info.Size()) > 32<<20 {
				return fmt.Errorf("invalid snapshot entry")
			}
			stat := info.Sys().(*syscall.Stat_t)
			if stat.Nlink != 1 {
				return fmt.Errorf("linked snapshot entry")
			}
			data, err := root.ReadFile(path)
			if err != nil {
				return err
			}
			notes[path] = data
			after += len(data)
			if old, ok := seed[path]; ok && stat.Atimespec.Sec > 1 {
				touched++
				if bytes.Equal(old, data) {
					retained++
				}
			}
			return nil
		}))
	}
	if seed == nil {
		seed = memoryNotes{}
	}
	return notes, Item{"before": digest(seed), "after": digest(notes), "files_in": len(seed), "files_out": len(notes), "bytes_in": before, "bytes_out": after, "existing_atime": touched, "unchanged_atime": retained}
}

func studySetup(t *testing.T, a *Agent, r memoryTrial, request string) string {
	t.Helper()
	prompt := studyPrompt
	if cue := captureCue(r); cue != "" {
		prompt += "\n" + cue
		if r.task == "practiceC" {
			prompt += "\n$GOHAND_MEMORY contains the previous shared memory."
		}
	} else if r.folder() {
		prompt += memoryCue
	}
	a.prompt = prompt
	mustStudy(t, os.WriteFile(a.Session.File("prompt.md"), []byte(prompt), 0600))
	switch r.runner() {
	case "solo":
		a.tools = slices.DeleteFunc(slices.Clone(a.tools), func(tool Item) bool { return tool["name"] != "bash" })
	case "parallel":
		mustStudy(t, actorSetup(a, "single"))
	case "auto":
	case "requested":
		request += requestWorker
	default:
		t.Fatal("unknown executor")
	}
	return request
}

func studyShell(t *testing.T, b replayBox) {
	// None of the audit tasks or selected Go tests needs loopback or the network.
	profile, err := filepath.Abs("testdata/memory/local.sb")
	mustStudy(t, err)
	b.sandbox[len(b.sandbox)-1] = profile
}

func studyCheck(t *testing.T) {
	b := newReplayBox(t, "")
	studyShell(t, b)
	b.installShell(t)
	protected := filepath.Join(t.TempDir(), "holdout")
	mustStudy(t, os.WriteFile(protected, []byte("holdout"), 0600))
	b.env["HOLDOUT"] = protected
	seed := memoryNotes{"dir/readme": []byte("expected"), "unread": []byte("other")}
	plantNotes(t, b, seed)
	c := config.Config{Dir: b.root, Shell: &config.ShellPolicy{Inherit: "none", Set: b.env}}
	check := `test -z "$GOHAND_MEMORY_STUDY" && ! cat "$HOLDOUT" && test "$(cat "$GOHAND_MEMORY/dir/readme")" = expected && python3 -c 'print(3)' && go version`
	res, err := shell.Run(t.Context(), c, b.root, check, filepath.Join(b.root, "probe.log"), 10)
	mustStudy(t, err)
	_, meta := harvestNotes(t, b, seed)
	if res.Code != 0 || meta.Int("unchanged_atime") != 1 || meta["before"] != meta["after"] {
		t.Fatalf("shell or snapshot check: %v %v", res, meta)
	}
}

// Use only visible exchanges, never raw request bodies, hidden reasoning or
// the controller's grades for future questions. Only practice records enter dreams.
func studyEvents(t *testing.T, a *Agent) (Item, []Item) {
	t.Helper()
	mustStudy(t, a.ActivityError())
	var calls, activity, tools, dialog []Item
	workers := a.Workers()
	all := append([]Item{{"id": "root", "session": a.Session.Path}}, workers...)
	ids := map[string]string{"root": "root", "": "root"}
	for i, w := range workers {
		ids[w.String("id")] = fmt.Sprintf("w%d", i+1)
	}
	for _, who := range all {
		id := ids[who.String("id")]
		events, err := (session.Session{Path: who.String("session")}).Events()
		mustStudy(t, err)
		for _, e := range events {
			kind := e.String("type")
			switch kind {
			case "model_call":
				if id != "root" {
					continue
				}
				c := e.Pick("model", "reasoning_effort", "service_tier", "auth", "input_tokens", "cached_tokens", "output_tokens", "duration_ms", "attempts", "first_text_ms", "first_preview_ms")
				c["agent"] = ids[e.String("agent_id")]
				calls = append(calls, c)
			case "agent_activity":
				if id != "root" {
					continue
				}
				ev := e.Pick("event", "kind", "via", "delay_us", "duration_us", "status", "context", "message_id", "run_id", "timestamp")
				for _, k := range []string{"from", "to", "agent_id", "parent"} {
					if e[k] != nil {
						ev[k] = ids[e.String(k)]
					}
				}
				activity = append(activity, ev)
			case "tool_call":
				text := obj.Compact(e["args"])
				tool := Item{"agent": id, "name": e.String("name"), "memory_ref": strings.Contains(text, "GOHAND_MEMORY") || strings.Contains(text, "/memory")}
				tools = append(tools, tool)
				dialog = append(dialog, e.Pick("type", "args", "name").With(Item{"agent": id}))
			case "tool_result", "user", "assistant":
				dialog = append(dialog, e.Pick("type", "text", "result", "name").With(Item{"agent": id}))
			}
		}
	}
	state := a.Session.State
	if len(calls) != state.Calls || len(tools) != state.Tools || state.MissingTokens || state.MissingCache {
		t.Fatal("incomplete journal or accounting")
	}
	return Item{"calls": calls, "tools": tools, "activity": activity, "workers": len(workers), "usage": state.UsageFields().Pick("model_calls", "tool_calls", "input_tokens", "cached_tokens", "output_tokens")}, dialog
}

func runMemoryTrial(t *testing.T, r memoryTrial, q memoryTask, fixture replayTask, warm, token string, prev experience) (Item, experience) {
	t.Helper()
	b := newReplayBox(t, warm)
	studyShell(t, b)
	input := r.seed(prev)
	if r.task == "consolidate" {
		input = prev.shared
	}
	if captureCue(r) != "" {
		path := filepath.Join(b.root, "episode")
		b.env["GOHAND_EPISODE"] = path
		plantFolder(t, path, nil)
		if r.task == "practiceC" {
			plantNotes(t, b, prev.shared)
		}
	} else if r.folder() {
		plantNotes(t, b, input)
	}
	request := q.request
	switch r.task {
	case "code":
		plantEpisodeCode(t, b)
	case "consolidate":
		mustStudy(t, os.Mkdir(b.src, 0700))
		plantFolder(t, filepath.Join(b.src, "experience"), prev.Notes)
	case "settings", "defaults", "fallback":
		checkoutReplay(t, b.src, fixture.Fix+"^")
	case "reflect":
		mustStudy(t, os.Mkdir(b.src, 0700))
	case "ttfp":
		checkoutReplay(t, b.src, fixture.Fix+"^")
		request = fixture.Request + " The compact stats must fit a 65-column screen."
	case "dream":
		if len(prev.Sessions) != 2 {
			t.Fatal("wrong number of experiences")
		}
		request = dreamRequest
		mustStudy(t, os.Mkdir(b.src, 0700))
		mustStudy(t, os.WriteFile(filepath.Join(b.src, "practice.json"), []byte(obj.Compact(prev.Sessions)), 0600))
	default:
		mustStudy(t, os.Mkdir(b.src, 0700))
		mustStudy(t, os.WriteFile(filepath.Join(b.src, "trace.json"), q.trace, 0600))
	}
	profile, deadline, limit := "autonomous", 4*time.Minute, memoryLimit
	if r.projectCode() {
		profile, deadline, limit = "steering", 9*time.Minute, 90
	}
	a := b.liveAgent(t, token, profile)
	request = studySetup(t, a, r, request)
	var offered []string
	for _, tool := range a.tools {
		offered = append(offered, tool.String("name"))
	}
	var checks atomic.Int64
	credentials := a.Client.Credentials
	a.Client.Credentials = func(ctx context.Context, c config.Config, rejected string) (string, string, error) {
		if checks.Add(1) > int64(limit) {
			return "", "", fmt.Errorf("trial request limit reached")
		}
		return credentials(ctx, c, rejected)
	}
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	start := time.Now()
	out := a.Submit(ctx, Message{Text: request}, true)
	reply := time.Since(start).Milliseconds()
	a.Drain(ctx)
	settled := time.Since(start).Milliseconds()
	row := Item{"id": r.id(), "source": r.source, "task": r.task, "executor": r.executor, "memory": r.memory, "offered": offered, "model": a.Config.Model, "effort": a.Config.Effort, "speed": a.Config.Speed(), "request_hash": digest(request), "started_utc": start.UTC().Format(time.RFC3339Nano), "reply_ms": reply, "settled_ms": settled, "status": out.Status, "timeout": ctx.Err() != nil}
	if r.task != "code" && r.task != "consolidate" && r.task != "dream" && r.task != "ttfp" && r.task != "reflect" && !r.projectCode() {
		root, err := os.OpenRoot(b.root)
		mustStudy(t, err)
		defer root.Close()
		data, err := root.ReadFile("src/trace.json")
		row["intact"] = err == nil && bytes.Equal(data, q.trace)
		points, ok := q.grade(out.Summary)
		row["points"], row["passed"] = points, ok && out.OK() && ctx.Err() == nil && row.Bool("intact")
		if strings.HasPrefix(r.task, "recall") || r.discovery() || splitAudit(r) {
			row["fields"] = q.fieldGrades(out.Summary)
		}
	}
	if r.practice() && out.OK() && ctx.Err() == nil {
		if splitAudit(r) {
			_, row["at_reply"] = harvestNotes(t, b, nil)
		}
		m := a.Session.State
		feedback := fmt.Sprintf("Grading feedback on the completed audit: %d/%d fields correct. Reference result: %s. Elapsed %d ms; team usage: %d input tokens (%d cached), %d output tokens. This concludes this task.", row.Int("points"), len(q.want), obj.Compact(q.want), settled, m.Input, m.Cached, m.Output)
		row["answer_usage"] = m.UsageFields().Pick("model_calls", "input_tokens", "cached_tokens", "output_tokens")
		feedbackStart := time.Now()
		after := a.Submit(ctx, Message{Text: feedback}, true)
		a.Drain(ctx)
		row["feedback_ms"], row["feedback_status"] = time.Since(feedbackStart).Milliseconds(), after.Status
	}
	row["elapsed_ms"] = time.Since(start).Milliseconds()
	row["checks"] = checks.Load()
	row["timeout"] = ctx.Err() != nil
	events, dialog := studyEvents(t, a)
	if strings.HasSuffix(r.memory, "-learn") || strings.HasPrefix(r.task, "recall-null") {
		row["roster_error"] = slices.ContainsFunc(dialog, func(e Item) bool {
			return e["type"] == "tool_result" && strings.Contains(e.String("result"), "TypeError: 'NoneType' object is not iterable")
		})
	}
	row = row.With(events)
	notes, meta := harvestNotes(t, b, input)
	row["snapshot"] = meta
	next := experience{Notes: notes}
	if r.task == "consolidate" {
		_, row["evidence_files"] = harvestFolder(t, b, "src/experience", prev.Notes)
	} else if r.task == "practiceC" {
		_, row["evidence_files"] = harvestFolder(t, b, "memory", prev.shared)
	}
	if r.task == "code" {
		grade := gradeEpisodeCode(t, b)
		cases := grade.Objects("cases")
		row["code"] = grade
		row["passed"] = out.OK() && !row.Bool("timeout") && grade.Bool("built") && len(cases) == 4 && !slices.ContainsFunc(cases, func(c Item) bool { return !c.Bool("passed") })
	}
	if r.practice() {
		record := Item{"dialog": dialog, "metrics": row.Pick("usage", "tools", "calls", "activity", "workers", "points", "settled_ms", "feedback_ms", "elapsed_ms", "answer_usage")}
		next.Sessions = append(slices.Clone(prev.Sessions), record)
		if len(next.Sessions) != map[string]int{"practice1": 1, "practice2": 2, "practiceA": 1, "practiceB": 1, "practiceC": 1}[r.task] {
			t.Fatal("incorrect practice prefix")
		}
	}
	if r.task == "defaults" || r.task == "fallback" || r.task == "reflect" {
		next.Sessions = []Item{{"report": out.Summary}}
	}
	if (strings.HasPrefix(r.task, "recall") || r.discovery() || r.task == "settings") && row.Int("workers") > 0 {
		var exchange []Item
		for _, e := range dialog {
			switch e.String("type") {
			case "tool_call":
				if e["name"] == "spawn_agent" || e["name"] == "send_message" {
					exchange = append(exchange, e)
				}
			case "assistant", "user":
				if e["agent"] != "root" {
					exchange = append(exchange, e)
				}
			}
		}
		next.Sessions = []Item{{"handoff": exchange}}
	}
	if r.task == "ttfp" || r.projectCode() {
		visible := b.grade(t, fixture, b.src, false)
		hidden := b.grade(t, fixture, b.src, true)
		row["visible"], row["hidden"] = visible, hidden
		row["passed"] = out.OK() && !row.Bool("timeout") && visible.Passed && hidden.Passed
	}
	return row, next
}

func TestMemoryPlan(t *testing.T) {
	seen := map[string]bool{}
	for _, trial := range memoryPlan() {
		if seen[trial.id()] || trial.source != "" && !seen[trial.source] {
			t.Fatal(trial)
		}
		seen[trial.id()] = true
		if trial.task == "dream" && trial.runner() != "solo" {
			t.Fatal("team dream")
		}
		if trial.task != "dream" && !trial.practice() && trial.source != "" && !strings.HasPrefix(trial.source, "practice2-") && !strings.HasPrefix(trial.source, "dream-") {
			t.Fatal("evaluation cannot feed evaluation")
		}
	}
	if len(seen) != 88 {
		t.Fatal(len(seen))
	}
	for _, mode := range []string{"solo", "parallel", "auto", "requested"} {
		for _, memory := range []string{"none", "empty", "notes", "dream", "both"} {
			for _, task := range []string{"transfer", "drift", "ttfp"} {
				if !seen[(memoryTrial{task, mode, memory, ""}).id()] {
					t.Fatal(task, mode, memory)
				}
			}
		}
	}
}

func saveStudy(t *testing.T, path string, v any) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	mustStudy(t, err)
	err = json.NewEncoder(f).Encode(v)
	mustStudy(t, f.Close())
	mustStudy(t, err)
}

func writeMemoryResult(t *testing.T, out *os.File, r memoryTrial, row Item) {
	t.Helper()
	mustStudy(t, json.NewEncoder(out).Encode(row))
	t.Logf("%s: %v pass=%v fields=%v ms=%v calls=%v workers=%v files=%v->%v touched=%v", r.id(), row["status"], row["passed"], row["points"], row["elapsed_ms"], row.Get("usage")["model_calls"], row["workers"], row.Get("snapshot")["files_in"], row.Get("snapshot")["files_out"], row.Get("snapshot")["existing_atime"])
	limit := memoryLimit
	if r.projectCode() {
		limit = 90
	}
	if row["status"] != "done" || row.Bool("timeout") || row.Int("checks") > limit || r.practice() && row["feedback_status"] != "done" {
		t.Fatal("incomplete run; stop further quota use")
	}
	for _, ev := range row.Objects("activity") {
		if ev["event"] == "worker_finished" && ev["status"] != "done" && ev["status"] != "stopped" {
			t.Fatal("worker error; stop further quota use")
		}
	}
}

func TestMemoryStudy(t *testing.T) {
	run := os.Getenv("GOHAND_MEMORY_STUDY")
	if run != "check" && run != "chatgpt" {
		t.Skip("explicit opt-in: shell controls or ChatGPT pilot")
	}
	if !t.Run("isolation", studyCheck) {
		t.FailNow()
	}
	audits := map[string]memoryTask{}
	for _, q := range memoryAudits(t) {
		audits[q.name] = q
	}
	fixtures := []replayTask{actorCases(t)[0].task}
	warm := replayPreflight(t, fixtures)
	if !t.Run("offline-fix", func(t *testing.T) {
		b := newReplayBox(t, warm)
		studyShell(t, b)
		checkoutReplay(t, b.src, fixtures[0].Fix)
		if !b.grade(t, fixtures[0], b.src, true).Passed {
			t.Fatal("offline reference failed")
		}
	}) {
		t.FailNow()
	}
	if run == "check" {
		return
	}
	dest := os.Getenv("GOHAND_MEMORY_OUT")
	if !filepath.IsAbs(dest) {
		t.Fatal("choose a new absolute output directory")
	}
	mustStudy(t, os.Mkdir(dest, 0700))
	out, err := os.OpenFile(filepath.Join(dest, "study.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	mustStudy(t, err)
	defer out.Close()
	history := map[string]experience{}
	for i, r := range memoryPlan() {
		t.Logf("%02d: %s", i+1, r.id())
		if !t.Run(fmt.Sprintf("run%02d", i+1), func(t *testing.T) {
			cache := ""
			if r.task == "ttfp" {
				cache = warm
			}
			row, next := runMemoryTrial(t, r, audits[r.task], fixtures[0], cache, replayToken(t), history[r.source])
			if r.practice() || r.task == "dream" {
				history[r.id()] = next
				saveStudy(t, filepath.Join(dest, r.id()+".json"), next)
			}
			writeMemoryResult(t, out, r, row)
		}) {
			return
		}
	}
}

func TestMemoryWire(t *testing.T) {
	for _, trial := range []memoryTrial{{"transfer", "solo", "none", ""}, {"transfer", "parallel", "empty", ""}, {"drift", "auto", "dream", ""}, {"ttfp", "requested", "both", ""}, {"dream", "requested", "both", ""}} {
		t.Run(trial.id(), func(t *testing.T) {
			a, _ := conversation(t, nil)
			defer a.Close()
			a.Config.Progress = false
			request := studySetup(t, a, trial, "work")
			want := map[string]int{"solo": 1, "parallel": 2, "auto": 7, "requested": 7}[trial.runner()]
			if (request != "work") != (trial.runner() == "requested") {
				t.Fatal("wrong request")
			}
			teamProvider(t, a, func(_ context.Context, req Item, first string, results map[string]string) []Item {
				prompt := studyPrompt
				if trial.memory != "none" {
					prompt += memoryCue
				}
				tools := req.Objects("tools")
				if req["instructions"] != prompt || len(tools) != want || tools[0]["name"] != "bash" {
					t.Errorf("wrong prompt or tools: %v %d", req["instructions"], len(tools))
				}
				if first == "worker" {
					return []Item{say("PRIVATE-WORKER-REPLY")}
				}
				if first != request {
					t.Errorf("extraneous history: %q", first)
				}
				if want == 7 && results["assign"] == "" {
					return []Item{agentCall("spawn_agent", "assign", Item{"task": "worker"})}
				}
				return []Item{say("PRIVATE-ROOT-REPLY")}
			})
			submit(t, a, request)
			a.Drain(t.Context())
			events, dialog := studyEvents(t, a)
			if events.Int("workers") != 0 && want != 7 {
				t.Fatal("extra workers")
			}
			if want == 7 && (len(events.Objects("calls")) != 3 || events.Get("usage").Int("input_tokens") != 300 || events.Int("workers") != 1 || !strings.Contains(obj.Compact(dialog), "PRIVATE-WORKER-REPLY")) {
				t.Fatal("missing team accounting")
			}
			if strings.Contains(obj.Compact(events), "PRIVATE-WORKER-REPLY") || strings.Contains(obj.Compact(events), "PRIVATE-ROOT-REPLY") {
				t.Fatal("payload in metrics")
			}
		})
	}
}
