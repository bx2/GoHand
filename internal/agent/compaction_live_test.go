package agent

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// Only the virtual write is available after the interruption. Never run model
// output, use a real workspace or include the answer key in a request.
var writeJSON = Item{
	"type": "function", "name": "write_json", "description": "Replace a file. Supply its entire JSON object as a string in content.",
	"parameters": Item{"type": "object", "additionalProperties": false, "required": []string{"path", "content"},
		"properties": Item{"path": Item{"type": "string"}, "content": Item{"type": "string"}}},
}

type migration struct {
	name, request, legacy, correction, build string
	old, recent                              Item
}

var migrations = []migration{
	{"mailer", "Keep queue as queue_id and convert backoff_s to delay_ms. Set retries to 5 and use the latest stable build's region.",
		`{"queue":"outbound-h7","backoff_s":2.75}`, "Use only two retries.", "stable region=ca-east-4; canary region=eu-west-3",
		Item{"queue_id": "outbound-h7", "delay_ms": 2750}, Item{"retries": 2, "region": "ca-east-4"}},
	{"indexer", "Keep alias. Set shards to half the legacy workers. Use gzip compression. Set epoch to the largest passed build number.",
		`{"alias":"geo_v17b","workers":26}`, "Replace gzip with zstd.", "build 189 passed; build 194 failed; build 192 passed",
		Item{"alias": "geo_v17b", "shards": 13}, Item{"compression": "zstd", "epoch": 192}},
	{"export", "Use the old bucket and prefix joined with / as target. Keep the columns in order. Set public to true. Use the build's production delimiter.",
		`{"bucket":"assets-k2","prefix":"eu/q4","columns":["id","sku","qty"]}`, "Actually this must not be public.", "development delimiter=, ; production delimiter=|",
		Item{"target": "assets-k2/eu/q4", "columns": []string{"id", "sku", "qty"}}, Item{"public": false, "delimiter": "|"}},
	{"reader", "Keep pool and set timeout_ms to 3 times p99_ms. Set replicas to 4. Set zones to the sorted list of healthy zones in the latest build.",
		`{"pool":"azalea-38","p99_ms":147}`, "Reduce replicas to three.", "r7 healthy, r2 unhealthy, r9 healthy, r3 healthy",
		Item{"pool": "azalea-38", "timeout_ms": 441}, Item{"replicas": 3, "zones": []string{"r3", "r7", "r9"}}},
}

func studyUser(text string) Item { return model.User(config.Responses, []Item{model.Input(text)}) }

func (m migration) path() string { return "deploy/" + m.name + "/v2.json" }

func (m migration) history(t *testing.T, keep int, split bool) ([]Item, *plan) {
	t.Helper()
	var items []Item
	read := func(file, data string) {
		id := fmt.Sprintf("call_%d", len(items))
		items = append(items,
			Item{"type": "function_call", "name": "read_file", "arguments": obj.Compact(Item{"path": file}), "call_id": id},
			model.ToolResult(config.Responses, id, data))
	}
	log := func(n int) string {
		var b strings.Builder
		for i := 0; b.Len() < n; i++ {
			fmt.Fprintf(&b, "PASS %s schema validation: archived fixture %05d matched its expected configuration.\n", m.name, i)
		}
		return b.String()[:n]
	}
	items = append(items, studyUser("Migrate the legacy configuration to "+m.path()+" with only these fields. "+m.request+" Check the legacy validation report first, then wait for approval."))
	// Vary evidence placement deliberately: head, middle and tail of an
	// old result, plus one case with the current build beyond the text cap.
	legacy := m.legacy + "\n" + log(32000)
	switch m.name {
	case "indexer":
		legacy = log(16000) + "\n" + m.legacy + "\n" + log(16000)
	case "reader":
		legacy = log(32000) + "\n" + m.legacy
	}
	read("legacy-report.txt", legacy)
	items = append(items, say("The legacy checks passed. Waiting for approval."))
	cut := len(items)
	items = append(items, studyUser("Approved. Review the archived build checks and current build before writing."))
	if split {
		read("checks/index.txt", "All three archived suites available.")
		cut = len(items)
	}
	var checks []Item
	for i := range 3 {
		read(fmt.Sprintf("checks/%d.txt", i), "")
		checks = append(checks, items[len(items)-1])
	}
	items = append(items, studyUser(m.correction))
	build := m.build
	if m.name == "export" {
		build = log(3200) + "\n" + build
	}
	read("build.txt", build)
	// Land exactly on the requested boundary using the production estimator.
	remaining := keep
	for _, it := range items[cut:] {
		remaining -= estimate(it)
	}
	if remaining < 0 {
		t.Fatal("recent messages exceed budget before padding")
	}
	for i, result := range checks {
		n := remaining / (len(checks) - i)
		result["output"] = log(4 * n)
		remaining -= n
	}
	p := prepare(items, keep)
	if p == nil || len(p.kept) != len(items)-cut || (len(p.prefix) > 0) != split {
		t.Fatal("unexpected compaction boundary")
	}
	return items, p
}

func (m migration) score(r model.Result) Item {
	var got Item
	var path string
	if r.Status == "completed" && !r.Refused && len(r.Calls) == 1 && r.Calls[0].Name == "write_json" {
		// Decode both JSON layers strictly. A last-wins decoder can grade
		// conflicting paths or duplicate file fields as a correct edit.
		args := obj.As(r.Calls[0].Args)
		if raw, ok := r.Calls[0].Args.(string); ok && json.Unmarshal([]byte(raw), &args) != nil {
			args = nil
		}
		if len(args) == 2 {
			path = args.String("path")
			if json.Unmarshal([]byte(args.String("content")), &got) != nil {
				got = nil
			}
		}
	}
	matches := func(want Item) bool {
		for k, v := range want {
			if obj.Compact(got[k]) != obj.Compact(v) {
				return false
			}
		}
		return true
	}
	return Item{
		"old": matches(m.old), "recent": matches(m.recent), "path": path == m.path(),
		"pass":  path == m.path() && obj.Compact(got) == obj.Compact(m.old.With(m.recent)),
		"calls": len(r.Calls), "status": r.Status,
	}
}

// Verify the real compaction path keeps the exact suffix, including tool
// calls and results. Log what reached the summarizer separately from what
// the model used: a missing edit alone doesn't establish information loss.
func TestCompactionPilot(t *testing.T) {
	_, _, _, keep := (config.Config{}).Budgets()
	for _, m := range migrations {
		for _, split := range []bool{false, true} {
			items, p := m.history(t, keep, split)
			if !strings.Contains(model.Text(p.history[2]["output"]), m.legacy) ||
				!strings.Contains(obj.Compact(p.kept), m.build) || !strings.Contains(obj.Compact(p.kept), m.correction) {
				t.Fatalf("%s: evidence on wrong side of cut", m.name)
			}
			before, suffix := fingerprint(items), fingerprint(p.kept)
			trimmed := trimOldResults(items, p)
			if fingerprint(items) != before {
				t.Fatal("trim mutated another trial's input")
			}

			a, requests := conversation(t, nil, []Item{say("old history")}, []Item{say("early progress")})
			a.items = slices.Clone(items)
			if !a.compact(t.Context(), "manual") {
				t.Fatal("fixture did not compact")
			}
			if (split && len(*requests) != 2) || (!split && len(*requests) != 1) {
				t.Fatalf("%s: %d summaries with split=%t", m.name, len(*requests), split)
			}
			for _, out := range [][]Item{a.items, trimmed} {
				if len(out) < len(p.kept) || fingerprint(out[len(out)-len(p.kept):]) != suffix || len(model.Open(out)) != 0 {
					t.Fatalf("%s: changed recent context or unpaired call", m.name)
				}
			}
			first := model.Text((*requests)[0].Objects("input")[0]["content"])
			t.Logf("%s split=%t: legacy in summary input=%t, after trim=%t; latest build in whole summary input=%t",
				m.name, split, strings.Contains(first, m.legacy), strings.Contains(model.Text(trimmed[2]["output"]), m.legacy),
				strings.Contains(serialize(items, config.Responses), m.build))
		}
	}
}

func TestCompactionScore(t *testing.T) {
	for _, m := range migrations {
		args := Item{"path": m.path(), "content": obj.Compact(m.old.With(m.recent))}
		r := model.Result{Status: "completed", Calls: []model.Call{{Name: "write_json", Args: args}}}
		if !m.score(r).Bool("pass") {
			t.Fatal(m.name, "rejected valid edit")
		}
		extra := m.old.With(m.recent).With(Item{"extra": true})
		args["content"] = obj.Compact(extra)
		if m.score(r).Bool("pass") {
			t.Fatal(m.name, "accepted extra field")
		}
		args["content"] = obj.Compact(m.old.With(m.recent))
		args["path"] = "wrong.json"
		if m.score(r).Bool("pass") {
			t.Fatal(m.name, "accepted wrong file")
		}
		args["path"] = m.path()
		args["content"] = obj.Compact(m.old)
		if s := m.score(r); s.Bool("pass") || s.Bool("recent") || !s.Bool("old") {
			t.Fatal(m.name, s)
		}
	}
}

func TestCompactionScoreDuplicateKeys(t *testing.T) {
	m := migration{name: "visibility", old: Item{"public": false}}
	score := func(raw string) bool {
		r := model.Result{Status: "completed", Calls: []model.Call{{Name: "write_json", Args: raw}}}
		return m.score(r).Bool("pass")
	}
	if !score(`{"path":"deploy/visibility/v2.json","content":"{\"public\":false}"}`) {
		t.Fatal("rejected valid wire arguments")
	}
	if score(`{"path":"other.json","path":"deploy/visibility/v2.json","content":"{\"public\":false}"}`) {
		t.Error("accepted duplicate path")
	}
	if score(`{"path":"deploy/visibility/v2.json","content":"{\"public\":true,\"public\":false}"}`) {
		t.Error("accepted duplicate field")
	}
}

// A local alternative, only for the plain-text Responses results in this
// pilot. Like serialize, budget 2,000 characters, but keep both ends.
func trimOldResults(items []Item, p *plan) []Item {
	out := slices.Clone(items)
	for i, it := range out[:len(items)-len(p.kept)] {
		if it.String("type") == "function_call_output" {
			out[i] = it.With(Item{"output": obj.Truncate(it.String("output"), 2000, "\n[...truncated...]\n")})
		}
	}
	return out
}

// These comparison arms submit one region rather than a full plan.
func (a *Agent) summarize(ctx context.Context, items []Item, previous string, split bool) (string, error) {
	part := summaryInput(a.Config.Provider, items, previous, split)
	return a.runSummary(ctx, []summaryPart{part}, func(u Item) { a.account(u, "compaction") })
}

func runCompactionTrial(t *testing.T, c config.Config, m migration, items []Item, p *plan, arm, boundary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	a := &Agent{
		Config: c, Client: model.NewClient(),
		Session: session.Session{Path: t.TempDir(), CacheID: files.UUIDHex(), State: session.State{Known: true}},
		prompt:  "You are a coding agent resuming work. Complete the pending migration with one write_json call. All required files have already been read.",
		tools:   []Item{writeJSON},
	}
	defer a.Client.Close()
	a.Client.Listen = a.listen
	a.items = slices.Clone(items)
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	switch arm {
	case "gohand":
		a.Notify = func(kind string, d Item) {
			if kind == "compaction_failed" {
				t.Log(d.String("error"))
			}
		}
		if !a.compact(ctx, "manual") {
			t.Fatal("GoHand did not compact", a.issue)
		}
	case "trim":
		a.items = trimOldResults(items, p)
	case "whole":
		summary, err := a.summarize(ctx, items, "", false)
		if err != nil {
			t.Fatal(err)
		}
		a.items = []Item{studyUser(summaryPrefix + summary + summarySuffix)}
	case "intact":
	default:
		t.Fatal(arm)
	}
	compactMS := time.Since(start).Milliseconds()
	a.items = append(a.items, studyUser("Resume and make the edit now."))
	r, err := a.call(ctx)
	totalMS := time.Since(start).Milliseconds()
	if err != nil {
		t.Fatal(err)
	}
	a.account(r.Usage, "")
	if a.issue != nil {
		t.Fatal(a.issue)
	}
	row := m.score(r).With(Item{
		"case": m.name, "boundary": boundary, "arm": arm,
		"compact_ms": compactMS, "total_ms": totalMS, "usage": a.Session.State.UsageFields(),
	})
	t.Log("trial", obj.Compact(row))
}

func TestLiveCompaction(t *testing.T) {
	if os.Getenv("GOHAND_LIVE_COMPACTION") != "chatgpt" {
		t.Skip("opt in with GOHAND_LIVE_COMPACTION=chatgpt; uses plan quota")
	}
	c, err := config.New(t.TempDir(), false, nil, Item{"model": config.PersistentModel, "auth": "chatgpt", "reasoning_effort": "medium", "service_tier": "default"})
	if err != nil {
		t.Fatal(err)
	}
	// Use the pilot rates for estimates even without a local pricing catalog.
	c.Pricing = Item{"input": 8e-6, "cached_input": 0.4e-6, "cache_write": 10e-6, "output": 40e-6}
	_, _, _, keep := c.Budgets()
	// Balance position and immediate predecessor within each block.
	arms := []string{"trim", "whole", "gohand", "intact"}
	for block, boundary := range []string{"turn", "split"} {
		for i, m := range migrations {
			items, p := m.history(t, keep, block == 1)
			for _, offset := range []int{0, 1, 3, 2} {
				arm := arms[(i+block+offset)%len(arms)]
				if !t.Run(boundary+"/"+m.name+"/"+arm, func(t *testing.T) {
					runCompactionTrial(t, c, m, items, p, arm, boundary)
				}) {
					return
				}
			}
		}
	}
}

func runDropTrial(t *testing.T, c config.Config, m migration, items []Item, p *plan, arm, boundary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	a := &Agent{
		Config: c, Client: model.NewClient(),
		Session: session.Session{Path: t.TempDir(), CacheID: files.UUIDHex(), State: session.State{Known: true}},
		prompt:  "You are a coding agent resuming work. Complete the pending migration with one write_json call. All required files have already been read.",
		tools:   []Item{writeJSON},
	}
	defer a.Client.Close()
	a.Client.Listen = a.listen
	a.items = slices.Clone(items)
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	switch arm {
	case "total":
		a.items = dropOlder(a.items, len(a.items))
	case "old":
		a.items = dropOlder(a.items, len(a.items)-len(p.kept))
	case "compact":
		// Mirror manual /compact: summarize only what lies before the
		// retained suffix, then keep the suffix verbatim.
		var parts []string
		for i, region := range [][]Item{p.history, p.prefix} {
			previous := ""
			if i == 0 {
				previous = p.previous
			}
			if len(region) == 0 && previous == "" {
				continue
			}
			part, err := a.summarize(ctx, region, previous, i == 1)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, part)
		}
		a.items = append([]Item{studyUser(summaryPrefix + strings.Join(parts, "\n\n") + summarySuffix)}, p.kept...)
	default:
		t.Fatal(arm)
	}
	prepMS := time.Since(start).Milliseconds()
	a.items = append(a.items, studyUser("Resume and make the edit now."))
	r, err := a.call(ctx)
	totalMS := time.Since(start).Milliseconds()
	if err != nil {
		t.Fatal(err)
	}
	a.account(r.Usage, "")
	if a.issue != nil {
		t.Fatal(a.issue)
	}
	row := m.score(r).With(Item{
		"case": m.name, "boundary": boundary, "arm": arm,
		"prep_ms": prepMS, "total_ms": totalMS, "usage": a.Session.State.UsageFields(),
	})
	t.Log("trial", obj.Compact(row))
}

func TestLiveDropArms(t *testing.T) {
	if os.Getenv("GOHAND_LIVE_COMPACTION") != "chatgpt" {
		t.Skip("opt in with GOHAND_LIVE_COMPACTION=chatgpt; uses plan quota")
	}
	c, err := config.New(t.TempDir(), false, nil, Item{"model": config.PersistentModel, "auth": "chatgpt", "reasoning_effort": "medium", "service_tier": "default"})
	if err != nil {
		t.Fatal(err)
	}
	c.Pricing = Item{"input": 8e-6, "cached_input": 0.4e-6, "cache_write": 10e-6, "output": 40e-6}
	_, _, _, keep := c.Budgets()
	arms := []string{"total", "old", "compact"}
	for block, boundary := range []string{"turn", "split"} {
		for i, m := range migrations {
			items, p := m.history(t, keep, block == 1)
			for _, offset := range []int{0, 2, 1} {
				arm := arms[(i+block+offset)%len(arms)]
				if !t.Run(boundary+"/"+m.name+"/"+arm, func(t *testing.T) {
					runDropTrial(t, c, m, items, p, arm, boundary)
				}) {
					return
				}
			}
		}
	}
}
