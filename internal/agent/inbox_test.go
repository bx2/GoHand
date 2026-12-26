package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
)

var exampleShell = ShellOutput{Command: "pwd", Output: "/work/example\n"}

func checkSharedOutput(t *testing.T, a *Agent, prompts ...string) {
	t.Helper()
	if got := a.Session.Prompts(); !slices.Equal(got, prompts) {
		t.Fatalf("got prompts %q, want %q", got, prompts)
	}
	if len(a.TakePending()) != 0 || strings.Count(obj.Compact(a.Items()), "/work/example") != 1 {
		t.Fatal("duplicated or lost shared output")
	}
	var shells int
	for _, e := range a.Session.Visible() {
		if e.String("type") == "shell" && e.String("output") == exampleShell.Output {
			shells++
		}
	}
	if shells != 1 {
		t.Fatalf("got %d shell history entries, want one", shells)
	}
}

func TestSharedOutputAtModelBoundary(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("ok")})
	a.Queue(Message{Text: "question one"})
	shared := a.QueueShell(exampleShell)
	a.Queue(Message{Text: "question two"})
	if _, ok := a.Unqueue(shared.ID); ok {
		t.Fatal("retracted a command as typed text")
	}
	submit(t, a, "primary")
	input := obj.Compact((*req)[0]["input"])
	if first, mid, last := strings.Index(input, "question one"), strings.Index(input, "/work/example"), strings.Index(input, "question two"); first < 0 || mid <= first || last <= mid {
		t.Fatal("reordered input", input)
	}
	checkSharedOutput(t, a, "primary", "question one", "question two")
}

func TestSharedOutputDuringSteering(t *testing.T) {
	a, _ := conversation(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		var req Item
		if err := ws.ReadJSON(&req); err != nil || req.String("type") != "response.create" {
			t.Error(req, err)
			return
		}
		send := func(kind string, data Item) {
			if err := ws.WriteJSON(Item{"type": kind, "response": data}); err != nil {
				t.Error(err)
			}
		}
		send("response.created", Item{"id": "r1"})
		a.QueueShell(exampleShell)
		var steer Item
		if err := ws.ReadJSON(&steer); err != nil || steer.String("type") != "response.steer" || steer.String("input") != exampleShell.text() {
			t.Error(steer, err)
			return
		}
		send("response.steer.accepted", nil)
		send("response.completed", Item{"status": "completed"})
		send("response.created", Item{"id": "r2"})
		send("response.completed", Item{"status": "completed", "output": []Item{say("answer")}})
	}))
	defer srv.Close()
	a.Config.Base, a.Config.Steering = srv.URL, true
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "primary")
	checkSharedOutput(t, a, "primary")
	last := a.Session.State.LastResponse
	if a.Session.State.Calls != 2 || last.FirstTextMS == 0 || last.FirstTextMS != last.DurationMS || last.Attempts != 1 {
		t.Fatal(a.Session.State)
	}
}

func TestImageQueuedDuringTool(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("c1", "printf tool-result")}, []Item{say("ok")})
	image := Item{"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo=", "detail": "auto"}
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" {
			if a.Queue(Message{Text: "[Image #1]", Images: []Item{image}}).Forwarded {
				t.Error("forwarded to a completed request")
			}
			a.Queue(Message{Text: "use this instead"})
		}
	}
	submit(t, a, "run a tool")
	if len(*requests) != 2 || len(a.TakePending()) != 0 {
		t.Fatal("wrong request count or pending input")
	}
	items := (*requests)[1].Objects("input")
	tool := slices.IndexFunc(items, func(m Item) bool { return m["type"] == "function_call_output" })
	if tool < 0 {
		t.Fatal("tool result not returned")
	}
	var users []Item
	for _, m := range items[tool+1:] {
		if m["role"] == "user" {
			users = append(users, m)
		}
	}
	if len(users) != 2 || model.Text(users[0]["content"]) != "[Image #1]" || model.Text(users[1]["content"]) != "use this instead" {
		t.Fatal("incorrect order of messages after tool result")
	}
	parts := users[0].Objects("content")
	if len(parts) != 2 || parts[1]["image_url"] != image["image_url"] || strings.Count(obj.Compact(items), image.String("image_url")) != 1 {
		t.Fatal("queued image missing or duplicated")
	}
}

func TestInterruptWhileApplyingSettings(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("c1", "printf done")})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "tool_start":
			a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Speed: "fast"})
			a.Queue(Message{Text: "unsent"})
		case "settings":
			cancel()
		case "delivered":
			t.Error("delivered a queued message after cancellation")
		}
	}
	out := a.Submit(ctx, Message{Text: "first"}, false)
	pending := a.TakePending()
	if out.Status != "interrupted" || len(*requests) != 1 || a.Config.Speed() != "fast" || len(pending) != 1 || pending[0].Text != "unsent" {
		t.Fatal(out.Status, len(*requests), a.Config.Speed(), pending)
	}
}

func TestReselectionDuringSwitchValidation(t *testing.T) {
	a, _ := conversation(t, Item{"model": "gpt-6.1-sol", "reasoning_effort": "high"})
	lock, err := a.Session.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	a.Session.State.Context = 260000
	pending, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: "gpt-5.4-mini", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	// The worker has taken Mini but hasn't finished validating its window.
	first := a.takeSettings()
	second, err := a.QueueSettings(pending.Preview, Settings{Switch: true, Model: a.Config.Model})
	if err != nil || second.Preview.Effort != "low" {
		t.Fatal("expected provisional effort while validation is pending", err)
	}
	if result := a.applySettings(first); result.Err == nil || !strings.Contains(result.Err.Error(), "/compact") {
		t.Fatal("expected budget rejection", result.Err)
	}
	// The worker reaches the next checkpoint before the terminal responds.
	if result := a.applySettings(a.takeSettings()); result.Change != second || result.Err != nil || !result.ModelSelected {
		t.Fatal("reselection was not applied", result.Err)
	}
	if saved, err := a.Session.Config(); err != nil || a.Config.Effort != "high" || saved.Effort != "high" {
		t.Fatal("inherited rejected model effort", a.Config.Effort, saved.Effort, err)
	}
}

func TestSettingsArrivingDuringSaveDoNotSkipInput(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("c1", "printf done")}, []Item{say("done")})
	const followUp = "stop before further changes"
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "tool_start":
			if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Speed: "fast"}); err != nil {
				t.Fatal(err)
			}
			a.Queue(Message{Text: followUp})
		case "settings":
			if d["result"].(SettingsResult).Change.Speed != "" {
				if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Effort: "low"}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	submit(t, a, "first")
	next := (*requests)[1]
	if next["service_tier"] != "fast" || next.Get("reasoning")["effort"] != "low" || strings.Count(obj.Compact(next["input"]), followUp) != 1 || len(a.TakePending()) != 0 {
		t.Fatal("settings overtook queued input", next["service_tier"], next["reasoning"], next["input"])
	}
}

func TestSettingsAndInputAtCompactionBoundaries(t *testing.T) {
	a, requests := conversation(t, Item{"compaction": Item{"enabled": true, "threshold_tokens": 10000, "keep_recent_tokens": 1}}, []Item{say("summary")}, []Item{say("answer")})
	if err := a.AddContext(strings.Repeat("older ", 10000)); err != nil {
		t.Fatal(err)
	}
	const followUp = "stop before further changes"
	speed := func(tier string) {
		if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Speed: tier}); err != nil {
			t.Fatal(err)
		}
	}
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "compaction_start":
			speed("fast")
		case "compaction":
			speed("fast")
			a.Queue(Message{Text: followUp})
		case "settings":
			// Simulate a downgrade while the previous choice is being saved.
			if d["result"].(SettingsResult).Change.Speed == "fast" {
				speed("standard")
			}
		}
	}
	submit(t, a, "first")
	if len(*requests) != 2 || len((*requests)[0].Objects("tools")) != 0 || len((*requests)[1].Objects("tools")) == 0 {
		t.Fatal("expected a summary and a continuation", len(*requests))
	}
	for i, req := range *requests {
		if req["service_tier"] != "default" {
			t.Errorf("request %d lost overlapping downgrade: %v", i, req["service_tier"])
		}
		if strings.Count(obj.Compact(req["input"]), followUp) != i {
			t.Errorf("follow-up must appear once in the continuation only (request %d)", i)
		}
	}
	if len(a.TakePending()) != 0 || !slices.Equal(a.Session.Prompts(), []string{"first", followUp}) {
		t.Fatal("follow-up was not committed once", a.Session.Prompts())
	}
}

func TestSwitchDuringCompactionChecksNewThreshold(t *testing.T) {
	const target = "gpt-6.2-sol"
	for _, when := range []string{"compaction_start", "compaction"} {
		t.Run(when, func(t *testing.T) {
			budgets := Item{"enabled": true, "threshold_tokens": 30000, "keep_recent_tokens": 20000,
				"model_overrides": Item{config.Responses + "/" + target: Item{"threshold_tokens": 10000, "keep_recent_tokens": 1000}}}
			a, requests := conversation(t, Item{"model": "gpt-6.1-sol", "compaction": budgets}, []Item{say("old summary")}, []Item{say("new summary")}, []Item{say("done")})
			for range 7 {
				if err := a.AddContext(strings.Repeat("older ", 3600)); err != nil {
					t.Fatal(err)
				}
			}
			a.Notify = func(kind string, d Item) {
				if kind == when && a.Config.Model != target {
					if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: target}); err != nil {
						t.Fatal(err)
					}
				}
			}
			submit(t, a, "first")
			last := (*requests)[len(*requests)-1]
			if when == "compaction_start" && len(*requests) != 2 {
				t.Fatal("expected only the new retention plan and continuation", len(*requests))
			}
			if last["model"] != target || len(last.Objects("tools")) == 0 || estimate(last.Objects("input")) > 10000 {
				t.Fatal("skipped the new model's threshold", last["model"], len(*requests), estimate(last.Objects("input")))
			}
		})
	}
}

func TestLargerBudgetAtSummaryBoundaryKeepsHistory(t *testing.T) {
	const target = "gpt-6.2-sol"
	budgets := Item{"enabled": true, "threshold_tokens": 10000, "keep_recent_tokens": 1,
		"model_overrides": Item{config.Responses + "/" + target: Item{"threshold_tokens": 30000}}}
	a, requests := conversation(t, Item{"model": "gpt-6.1-sol", "compaction": budgets}, []Item{say("answer")}, []Item{say("unexpected")})
	if err := a.AddContext(strings.Repeat("older ", 10000)); err != nil {
		t.Fatal(err)
	}
	a.Notify = func(kind string, d Item) {
		if kind == "compaction_start" {
			if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: target}); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit(t, a, "first")
	first := (*requests)[0]
	if len(*requests) != 1 || first["model"] != target || len(first.Objects("tools")) == 0 || !strings.Contains(obj.Compact(first["input"]), "older ") {
		t.Fatal("summarized under the obsolete budget", len(*requests), first["model"])
	}
}

func TestWindowIncreaseBetweenSummaryParts(t *testing.T) {
	a, requests := conversation(t, Item{"model": config.PersistentModel, "compaction": Item{"enabled": false, "keep_recent_tokens": 1}}, []Item{say("old history")}, []Item{say("unnecessary summary")})
	lock, err := a.Session.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := a.Config.SetWindow("272000"); err != nil {
		t.Fatal(err)
	}
	a.items = []Item{
		model.User(a.Config.Provider, []Item{model.Input(strings.Repeat("older ", 200))}), say("ok"),
		model.User(a.Config.Provider, []Item{model.Input("current")}), say(strings.Repeat("long ", 210000)),
	}
	a.Notify = func(kind string, d Item) {
		if kind == "usage" {
			if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "872000"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if a.compact(t.Context(), "") != compactionSkipped || len(*requests) != 1 || a.Config.Window != 872000 || len(a.items) != 4 {
		t.Fatal("expected to keep original history after the window increased", len(*requests), a.Config.Window, len(a.items))
	}
}

func TestShrinkChecksDestinationEstimate(t *testing.T) {
	settings := Item{
		"model":         config.PersistentModel,
		"model_options": Item{config.PersistentModel: Item{"context_window": 872000}},
		"compaction":    Item{"reserve_tokens": 240000, "keep_recent_tokens": 1},
	}
	a, requests := conversation(t, settings, []Item{call("c1", "printf done")}, []Item{say("finished")}, []Item{say("unexpected")})
	if err := a.AddContext(strings.Repeat("older ", 17000)); err != nil {
		t.Fatal(err)
	}
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" {
			if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: "gpt-5.4-mini"}); err != nil {
				t.Fatal(err)
			}
			a.Queue(Message{Text: strings.Repeat("extra ", 7000)})
		}
	}
	submit(t, a, "first")
	if len(*requests) != 2 || (*requests)[1]["model"] != config.PersistentModel || len((*requests)[1].Objects("tools")) == 0 || !a.InputHeld() {
		t.Fatal("switched into a budget that requires a paid summary", len(*requests), a.Config.Model)
	}
}

func TestInputAfterShrinkValidation(t *testing.T) {
	for _, next := range []bool{false, true} {
		a, _ := conversation(t, Item{"model": config.PersistentModel, "context_window": 872000})
		if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "272000"}); err != nil {
			t.Fatal(err)
		}
		a.Session.State.Context = 240000
		a.Session.State.Request = a.signature(a.Config)
		a.Session.State.Prefix = fingerprint(a.items)
		a.Session.State.Count = len(a.items)
		a.Notify = func(kind string, d Item) {
			if kind == "settings" {
				if err := d["result"].(SettingsResult).Err; err != nil {
					t.Fatal(err)
				}
				// The save is complete, but neither notification nor queued input
				// has been processed yet. Simulate an Enter in this interval.
				a.Queue(Message{Text: strings.Repeat("word ", 20000)})
			}
		}
		if err := a.withWriter(func() error { a.applyPendingSettings(); return nil }); err != nil {
			t.Fatal(err)
		}
		if !next && a.addPendingInput(t.Context()) {
			t.Fatal("delivered oversized input after the window check")
		}
		if pending := a.TakePending(); len(pending) != 1 || !pending[0].Restore {
			t.Fatal("late prompt not returned for review", next)
		}
	}
}

func TestShrinkChecksLiveContextAtDrain(t *testing.T) {
	for _, scenario := range []string{"shell", "compacted", "expanded"} {
		t.Run(scenario, func(t *testing.T) {
			a, _ := conversation(t, Item{"model": config.PersistentModel, "context_window": 872000})
			a.Session.State.Context = 253000
			a.Session.State.Request = a.signature(a.Config)
			a.Session.State.Prefix = fingerprint(a.items)
			a.Session.State.Count = len(a.items)
			preset := func(name string) {
				if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: name}); err != nil {
					t.Fatal(err)
				}
			}
			preset("272000")
			if err := a.withWriter(func() error { a.applyPendingSettings(); return nil }); err != nil || a.Config.Window != 272000 {
				t.Fatal("shrink failed", err)
			}
			large := strings.Repeat("word ", 8000)
			if scenario == "shell" {
				a.QueueShell(ShellOutput{Command: "cmd", Output: large})
				if a.addPendingInput(t.Context()) {
					t.Fatal("late shared output exceeded the new window")
				}
				if pending := a.TakePending(); len(pending) != 1 || pending[0].Shell == nil || !pending[0].OverBudget {
					t.Fatal("lost the held output")
				}
				return
			}
			a.Queue(Message{Text: large})
			if scenario == "expanded" {
				preset("872000")
				if r := a.FinishSettings(); r.Err != nil {
					t.Fatal(r.Err)
				}
			} else {
				// Successful compaction invalidates the measured prefix.
				a.Session.State.Prefix = ""
				a.Session.State.Pending = true
			}
			if pending := a.TakePending(); len(pending) != 1 || pending[0].Restore {
				t.Fatal("held a prompt despite the new headroom")
			}
		})
	}
}

func TestHeldPromptStillCountsSharedShellOnShrink(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "context_window": 872000})
	a.Session.State.Context = 254000
	a.Session.State.Request = a.signature(a.Config)
	a.Session.State.Prefix = fingerprint(a.items)
	a.Session.State.Count = len(a.items)
	a.Queue(Message{Text: strings.Repeat("held ", 8000)})
	a.AcknowledgeSettings(true)
	next := a.Config
	next.Window = 272000
	if err := a.checkWindow(a.Config, next); err != nil {
		t.Fatal("counted an unsent draft", err)
	}
	a.QueueShell(ShellOutput{Command: "cmd", Output: strings.Repeat("x", 32000)})
	if err := a.checkWindow(a.Config, next); err == nil {
		t.Fatal("ignored shared output during a second window reduction")
	}
	a.guardShrink, a.Config = true, next
	if q := a.TakePending(); len(q) != 2 || !q[0].Restore || !q[1].OverBudget {
		t.Fatal("missed late shell output behind a held draft")
	}
}

func TestWindowRecheckKeepsDowngrade(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "service_tier": "fast", "context_window": 872000})
	// The runtime check passes but the writer's check against the larger
	// saved window rejects the same edit, as with input arriving mid-save.
	if err := a.Config.SetWindow("272000"); err != nil {
		t.Fatal(err)
	}
	a.Session.State.Context = 254000
	a.Session.State.Request = a.signature(a.Config)
	a.Session.State.Prefix = fingerprint(a.items)
	a.Session.State.Count = len(a.items)
	a.Queue(Message{Text: strings.Repeat("late ", 8000)})
	if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: a.Config.Model, Speed: "standard", Window: "272000"}); err != nil {
		t.Fatal(err)
	}
	r := a.FinishSettings()
	saved, err := a.Session.Config()
	if err != nil || r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") || len(r.Windows) != 0 || !r.ModelSelected || saved.Window != 872000 || saved.Tier != "default" || a.Config.Tier != "default" {
		t.Fatal("late window failure lost Standard", err, r.Err, saved.Window, saved.Tier, a.Config.Tier)
	}
}

func TestSwitchAfterShrinkChecksDestinationEstimate(t *testing.T) {
	for _, when := range []string{"same batch", "during save"} {
		t.Run(when, func(t *testing.T) {
			settings := Item{
				"model":         config.PersistentModel,
				"model_options": Item{config.PersistentModel: Item{"context_window": 872000}},
				"compaction":    Item{"reserve_tokens": 240000, "keep_recent_tokens": 1},
			}
			a, requests := conversation(t, settings, []Item{call("c1", "printf done")}, []Item{say("finished")}, []Item{say("unexpected")})
			if err := a.AddContext(strings.Repeat("older ", 24000)); err != nil {
				t.Fatal(err)
			}
			queueSwitch := func() {
				if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: "gpt-5.4-mini"}); err != nil {
					t.Fatal(err)
				}
				a.Queue(Message{Text: "only for Mini"})
			}
			a.Notify = func(kind string, d Item) {
				switch kind {
				case "tool_start":
					if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "272000"}); err != nil {
						t.Fatal(err)
					}
					if when == "same batch" {
						queueSwitch()
					}
				case "settings":
					if when == "during save" && len(d["result"].(SettingsResult).Windows) > 0 {
						queueSwitch()
					}
				}
			}
			submit(t, a, "first")
			if len(*requests) != 2 || (*requests)[1]["model"] != config.PersistentModel || len((*requests)[1].Objects("tools")) == 0 || a.Config.Window != 272000 || !a.InputHeld() {
				t.Fatal("expected accepted shrink, rejected switch and no summary", len(*requests), a.Config.Model, a.Config.Window, a.InputHeld())
			}
		})
	}
}

func TestSwitchAfterFinalResponseShrink(t *testing.T) {
	const mini = "gpt-5.4-mini"
	settings := Item{"context_window": 500000, "model_options": Item{mini: Item{"context_window": 272000}}}
	a, requests := conversation(t, settings, []Item{say("finished")}, []Item{say("answer")}, []Item{say("unexpected")})
	if err := a.AddContext(strings.Repeat("old ", 246000)); err != nil {
		t.Fatal(err)
	}
	a.Notify = func(kind string, d Item) {
		if kind == "assistant" {
			// The measured prefix fits, but Mini must use the larger transcript estimate.
			a.Session.State.Context = 182000
			if _, err := a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Window: "272000"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit(t, a, strings.Repeat("now ", 25000))
	a.Notify = nil
	if a.Config.Window != 272000 {
		t.Fatal("final-response shrink was not applied", a.Config.Window)
	}
	a.AcknowledgeSettings(false)
	a.TakePending() // The terminal drains the inbox even without a follow-up.

	if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: mini}); err != nil {
		t.Fatal(err)
	}
	r := a.FinishSettings()
	if r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") || r.ModelSelected {
		t.Error("expected a /compact rejection", r.Config.Model, r.Err)
	}
	a.AcknowledgeSettings(r.Err != nil)
	submit(t, a, "second")
	if len(*requests) != 2 || (*requests)[1]["model"] != config.DefaultModel || len((*requests)[1].Objects("tools")) == 0 {
		t.Fatal("expected the original model without a summary", len(*requests), a.Config.Model)
	}
}

func TestRejectionCannotRepricePendingSwitch(t *testing.T) {
	for _, order := range []string{"switch", "another edit"} {
		t.Run(order, func(t *testing.T) {
			a, _ := conversation(t, Item{"model": "gpt-6.2-sol", "service_tier": "fast"})
			a.Session.State.Context = 300000
			lock, err := a.Session.Lock()
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			first, err := a.QueueSettings(a.Config, Settings{Model: config.PersistentModel, Switch: true, Speed: "standard", Window: "272000"})
			if err != nil {
				t.Fatal(err)
			}
			a.takeSettings()
			// The next selection inherits provisional Standard during validation.
			next, err := a.QueueSettings(first.Preview, Settings{Model: "gpt-6.1-sol", Switch: true})
			if err != nil || next.Preview.Tier != "default" {
				t.Fatal("expected Standard preview", err)
			}
			r := a.applySettings(first)
			if r.Err == nil || !strings.Contains(r.Err.Error(), "/compact") {
				t.Fatal("expected a rejected shrink", r.Err)
			}
			a.committed = &r.Config
			if order == "another edit" {
				next, err = a.QueueSettings(next.Preview, Settings{Model: next.Model, Effort: "high"})
				if err != nil || next.Preview.Tier != "default" {
					t.Fatal("an unrelated edit changed the price", err)
				}
			}
			result := a.applySettings(a.takeSettings())
			saved, err := a.Session.Config()
			if err != nil || result.Err == nil || result.ModelSelected || a.Config.Model != "gpt-6.2-sol" || saved.Model != a.Config.Model {
				t.Fatal("switched at an unconfirmed price", a.Config.Model, a.Config.Tier, result.Err, err)
			}
		})
	}
}

func TestFollowUpDoesNotRepeatFailedSummary(t *testing.T) {
	a, requests := conversation(t, Item{"compaction": Item{"enabled": true, "threshold_tokens": 10000, "keep_recent_tokens": 1000}}, []Item{say("")}, []Item{say("answer")}, []Item{say("unexpected")})
	if err := a.AddContext(strings.Repeat("older ", 10000)); err != nil {
		t.Fatal(err)
	}
	const followUp = "additional question"
	a.Notify = func(kind string, _ Item) {
		if kind == "compaction_failed" {
			a.Queue(Message{Text: followUp})
		}
	}
	submit(t, a, strings.Repeat("now ", 1100))
	if len(*requests) != 2 || len((*requests)[0].Objects("tools")) != 0 || len((*requests)[1].Objects("tools")) == 0 || strings.Count(obj.Compact((*requests)[1]["input"]), followUp) != 1 {
		t.Fatal("expected one failed summary, then the main request with the follow-up", len(*requests))
	}
}

func TestNewModelCanCompactAfterFailedSummary(t *testing.T) {
	const target = "gpt-6.2-sol"
	policy := Item{"enabled": true, "threshold_tokens": 10000, "keep_recent_tokens": 1000,
		"model_overrides": Item{config.Responses + "/" + target: Item{"threshold_tokens": 8000}}}
	a, requests := conversation(t, Item{"compaction": policy}, []Item{say("")}, []Item{say("summary")}, []Item{say("answer")})
	if err := a.AddContext(strings.Repeat("older ", 10000)); err != nil {
		t.Fatal(err)
	}
	a.Notify = func(kind string, _ Item) {
		if kind == "compaction_failed" {
			if _, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: target}); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit(t, a, strings.Repeat("now ", 1100))
	if len(*requests) != 3 || (*requests)[1]["model"] != target || len((*requests)[1].Objects("tools")) != 0 || !strings.Contains(obj.Compact((*requests)[2]["input"]), "summary") {
		t.Fatal("the failed summary disabled the new model's compaction policy", len(*requests))
	}
}

func TestSmallerWindowWithEqualInputBudget(t *testing.T) {
	const target = "gpt-5.4-mini"
	a, requests := conversation(t, Item{"context_window": 32768, "compaction": Item{"reserve_tokens": 16384, "model_overrides": Item{config.Responses + "/" + target: Item{"reserve_tokens": 8192}}}}, []Item{say("finished")})
	original := a.Config
	a.Notify = func(kind string, d Item) {
		if kind == "settings" {
			result := d["result"].(SettingsResult)
			if result.Err == nil || !strings.Contains(result.Err.Error(), "/compact") || !a.InputHeld() {
				t.Fatal("expected rejection with the queued input held", result.Err)
			}
			a.AcknowledgeSettings(result.Err != nil)
		}
		if kind != "assistant" {
			return
		}
		a.Session.State.Context = 13000
		change, err := a.QueueSettings(a.Config, Settings{Switch: true, Model: target, Window: "24576"})
		if err != nil {
			t.Fatal(err)
		}
		if inputLimit(original) != inputLimit(change.Preview) || original.Window <= change.Preview.Window {
			t.Fatal("expected a smaller window with the same input limit", original.Window, change.Preview.Window)
		}
		a.Queue(Message{Text: strings.Repeat("more", 4500)})
	}
	submit(t, a, "first")
	pending := a.TakePending()
	if len(*requests) != 1 || a.Config.Model != original.Model || a.Config.Window != original.Window || len(pending) != 1 || !pending[0].Restore {
		t.Fatal("smaller window released oversized input", a.Config.Model, a.Config.Window, len(pending))
	}
}
