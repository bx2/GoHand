package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// Keep the original pilot's evidence and exact cut. Add six older reads to
// make the model distinguish the migration report from other validation logs.
func recoveryHistory(t *testing.T, m migration, split bool) []Item {
	_, _, _, keep := (config.Config{}).Budgets()
	items, p := m.history(t, keep, split)
	prefix := []Item{items[0]}
	for i := range 6 {
		id := fmt.Sprintf("archive_%d", i)
		text := strings.Repeat(fmt.Sprintf("PASS archived validation %d: unrelated service configuration unchanged.\n", i), 180)
		prefix = append(prefix, agentCall("read_file", id, Item{"path": id + ".txt"}), model.ToolResult(config.Responses, id, text))
	}
	out := append(prefix, items[1:]...)
	if cut := prepare(out, keep); cut == nil || fingerprint(cut.kept) != fingerprint(p.kept) || (len(cut.prefix) > 0) != split {
		t.Fatal("longer history changed cut")
	}
	return out
}

// Populate the append-only source that session_search actually reads. Never
// expose the grading key, execute a generated command or write a proposed edit.
func recoveryAgent(t *testing.T, c config.Config, items []Item, search bool) *Agent {
	t.Helper()
	a := &Agent{
		Config: c, Client: model.NewClient(),
		Session: session.Session{Path: t.TempDir(), CacheID: files.UUIDHex(), State: session.State{Known: true}},
		prompt:  "You are a coding agent resuming work. Complete the pending migration with one write_json call. All required files have already been read.",
		tools:   []Item{writeJSON},
	}
	t.Cleanup(a.Client.Close)
	a.Client.Listen = a.listen
	if search {
		for _, tool := range model.Tools("pilot") {
			if tool.String("name") == "session_search" {
				a.tools = append(a.tools, tool)
			}
		}
		if len(a.tools) != 2 {
			t.Fatal("missing session_search")
		}
	}
	for _, it := range items {
		switch it.String("type") {
		case "function_call":
			call := model.Calls(it)[0]
			args, err := call.Arguments()
			if err != nil {
				t.Fatal(err)
			}
			a.record("tool_call", Item{"id": call.ID, "name": call.Name, "args": args})
		case "function_call_output":
			a.record("tool_result", Item{"id": model.AnswerID(it), "name": "read_file", "result": it.String("output")})
		default:
			a.record(it.String("role"), Item{"text": model.Text(it["content"])})
		}
	}
	a.items = items
	if err := a.save("idle"); err != nil {
		t.Fatal(err)
	}
	return a
}

func runRecoveryTrial(t *testing.T, c config.Config, m migration, arm, boundary string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	strategy, search := strings.CutSuffix(arm, "+search")
	a := recoveryAgent(t, c, recoveryHistory(t, m, boundary == "split"), search)
	start := time.Now()
	switch strategy {
	case "intact":
	case "trim":
		if !a.trimOlder(ctx, "manual") {
			t.Fatal("did not trim", a.issue)
		}
	case "mask":
		if !maskForPilot(ctx, a) {
			t.Fatal("did not mask", a.issue)
		}
	case "compact":
		if !a.compact(ctx, "manual") {
			t.Fatal("did not compact", a.issue)
		}
	default:
		t.Fatal(arm)
	}
	prep := time.Since(start)
	a.items = append(a.items, studyUser("Resume and make the edit now."))
	var r model.Result
	var searches, hits, firstInput int
	for {
		var err error
		r, err = a.call(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.account(r.Usage, "")
		if searches == 0 {
			firstInput = a.Session.State.LastResponse.Input
		}
		// Only pure search rounds may continue; score the first proposed
		// edit, text-only response, mixed call or exhausted budget as-is.
		if !search || r.Status != "completed" || r.Refused || len(r.Calls) == 0 || searches+len(r.Calls) > 6 {
			break
		}
		onlySearch := true
		for _, call := range r.Calls {
			if call.Name != "session_search" {
				onlySearch = false
			}
		}
		if !onlySearch {
			break
		}
		a.items = append(a.items, r.Items...)
		for i, call := range r.Calls {
			if err := a.tool(ctx, call, i+1, i == len(r.Calls)-1); err != nil {
				t.Fatal(err)
			}
			searches++
			if returnedLegacy(a.items[len(a.items)-1].String("output"), m.legacy) {
				hits++
			}
		}
	}
	if a.issue != nil {
		t.Fatal(a.issue)
	}
	row := m.score(r).With(Item{
		"case": m.name, "boundary": boundary, "arm": arm, "searches": searches, "legacy_hits": hits,
		"prep_ms": prep.Milliseconds(), "total_ms": time.Since(start).Milliseconds(), "usage": a.Session.State.UsageFields(),
	})
	row["first_input_tokens"] = firstInput
	t.Log("trial", obj.Compact(row))
}

func TestLiveRecovery(t *testing.T) {
	liveComparison(t, "GOHAND_LIVE_RECOVERY", []string{"intact", "trim", "trim+search", "compact", "compact+search"})
}

func TestLiveMasking(t *testing.T) {
	liveComparison(t, "GOHAND_LIVE_MASKING", []string{"trim+search", "mask+search"})
}

func liveComparison(t *testing.T, option string, arms []string) {
	t.Helper()
	if os.Getenv(option) != "chatgpt" {
		t.Skipf("opt in with %s=chatgpt; uses plan quota", option)
	}
	c, err := config.New(t.TempDir(), false, nil, Item{"model": config.PersistentModel, "auth": "chatgpt", "reasoning_effort": "medium", "service_tier": "default"})
	if err != nil {
		t.Fatal(err)
	}
	c.Pricing = Item{"input": 8e-6, "cached_input": 0.4e-6, "cache_write": 10e-6, "output": 40e-6}
	for block, boundary := range []string{"turn", "split"} {
		for i, m := range migrations {
			for j := range arms {
				arm := arms[(i+block+j)%len(arms)]
				if !t.Run(boundary+"/"+m.name+"/"+arm, func(t *testing.T) {
					runRecoveryTrial(t, c, m, arm, boundary)
				}) {
					return
				}
			}
		}
	}
}

func returnedLegacy(output, legacy string) bool {
	var page session.SearchPage
	if json.Unmarshal([]byte(output), &page) != nil {
		return false
	}
	for _, match := range page.Matches {
		if match.String("type") == "tool_result" && strings.Contains(match.String("text"), legacy) {
			return true
		}
	}
	return false
}

func TestRecoveryHistory(t *testing.T) {
	for _, m := range migrations {
		for _, split := range []bool{false, true} {
			a := recoveryAgent(t, config.Config{Provider: config.Responses}, recoveryHistory(t, m, split), true)
			if !a.trimOlder(t.Context(), "manual") || len(model.Open(a.items)) != 0 {
				t.Fatal("expected trimmed, paired context")
			}
			retained := false
			for _, it := range a.items {
				if strings.Contains(model.Text(it["output"]), m.legacy) {
					retained = true
				}
			}
			if retained != (m.name != "indexer") {
				t.Fatal("unexpected evidence after trim", m.name)
			}
			call := model.Call{ID: "find", Name: "session_search", Args: Item{"query": m.legacy}}
			if err := a.tool(t.Context(), call, 1, true); err != nil || !returnedLegacy(a.items[len(a.items)-1].String("output"), m.legacy) {
				t.Fatal("missing logged evidence", m.name, err)
			}
		}
	}
}
