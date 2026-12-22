package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/termui"
)

// Hold each request until the terminal has handled the desired keystrokes.
func settingsApp(t *testing.T) (*app, func() Item, func(Item, int)) {
	t.Helper()
	requests, replies := make(chan Item, 2), make(chan Item, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		requests <- req
		select {
		case reply := <-replies:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(reply)
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("no test reply")
		}
	}))
	t.Cleanup(srv.Close)
	u := sessionApp(t, srv.URL)
	t.Cleanup(u.interrupt)
	u.screen.Width, u.screen.Height = 100, 30
	u.opts.settings["api_base"] = srv.URL
	if err := config.Save(u.opts.settings); err != nil {
		t.Fatal(err)
	}
	request := func() Item {
		t.Helper()
		select {
		case req := <-requests:
			return req
		case <-time.After(5 * time.Second):
			t.Fatal("no model request")
			return nil
		}
	}
	reply := func(output Item, tokens int) {
		replies <- Item{"status": "completed", "output": []Item{output}, "usage": Item{"input_tokens": tokens, "output_tokens": 10}}
	}
	return u, request, reply
}

func TestSettingsBetweenRequests(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel + " high")
	u.submit("/window default")
	u.submit("first")
	first := request()
	if first["service_tier"] != nil || first.Get("reasoning").String("effort") != "high" {
		t.Fatal("unexpected initial settings")
	}
	u.editor.Set("draft")
	for _, pair := range [][2]string{{"/speed", termui.Faster}, {"/effort", termui.Lower}, {"/window", termui.Larger}} {
		u.submit(pair[0])
		if u.panel == nil {
			t.Fatal("no picker", pair[0])
		}
		u.key(pair[1])
		u.key(termui.Enter)
	}
	u.submit("/effort low")
	u.key(termui.Larger)
	u.observe("context_window", Item{"window": 272000})
	if line := ansi.Strip(u.footer()); !strings.Contains(line, "pending") || !strings.Contains(line, "872k") || !strings.Contains(line, "⚡") || u.c.Effort != "low" || u.editor.Text != "draft" {
		t.Fatal(line, u.c.Effort, u.editor.Text)
	}
	if saved, err := u.s.Config(); err != nil || saved.Speed() != "standard" || saved.Effort != "high" || saved.Window != 272000 {
		t.Fatal("changed settings during the active request", err)
	}
	u.submit("extra input")
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	next := request()
	input := obj.Compact(next["input"])
	if next["service_tier"] != "fast" || next.Get("reasoning")["effort"] != "low" || !strings.Contains(input, "function_call_output") || !strings.Contains(input, "extra input") {
		t.Fatal("wrong continuation", next["reasoning"], next["service_tier"], input)
	}
	if saved, err := u.s.Config(); err != nil || saved.Speed() != "fast" || saved.Effort != "low" || saved.Window != 872000 {
		t.Fatal("didn't save before the continuation", err)
	}
	// The worker already took the first batch. Its event must not clear a
	// newer edit, even if the second request ends without another tool call.
	u.key(termui.Slower)
	for {
		ev := nextShellEvent(t, u)
		u.observe(ev.kind, ev.data)
		if ev.kind == "settings" {
			break
		}
	}
	if u.pendingSettings == nil || u.c.Speed() != "standard" {
		t.Fatal("older acknowledgement erased a newer choice")
	}
	reply(model.Assistant(config.Responses, "finished"), 180)
	finishImageTurn(t, u)
	if u.pendingSettings != nil || u.c.Speed() != "standard" || u.a.Config.Speed() != "standard" || u.s.State.Calls != 2 || u.editor.Text != "draft" {
		t.Fatal("lost the final change or draft", u.footer(), u.editor.Text)
	}
	prefs, err := config.Load()
	if err != nil || prefs.Get("model_options").Get(config.PersistentModel).Int("context_window") != 872000 || prefs["service_tier"] != nil || prefs["reasoning_effort"] != nil {
		t.Fatal(prefs, err)
	}
}

func TestQueuedSettingsBeforeFollowUp(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	u.key("\x1bp")
	if u.panel == nil || u.panel.Title != "Model" {
		t.Fatal("no model picker")
	}
	u.key(termui.Esc)
	u.submit("/model " + config.PersistentModel + " persistent")
	u.submit("/window maximum")
	u.submit("/speed fast")
	u.submit("second")
	reply(model.Assistant(config.Responses, "done"), 100)
	for u.s.State.Calls == 0 || len(u.queued) != 0 {
		ev := nextShellEvent(t, u)
		if ev.done != nil {
			ev.done()
		} else {
			u.observe(ev.kind, ev.data)
		}
	}
	second := request()
	if second["model"] != config.PersistentModel || second.Get("reasoning").Get("experimental")["persistent"] == nil || second["service_tier"] != "fast" || u.c.Window != 872000 || u.pendingSettings != nil {
		t.Fatal("queued follow-up missed settings", u.footer(), second["reasoning"])
	}
	u.submit("/window extended")
	u.submit("/effort medium")
	reply(model.Assistant(config.Responses, "finished"), 490000)
	finishImageTurn(t, u)
	saved, err := u.s.Config()
	if err != nil || saved.Window != 872000 || u.c.Window != 872000 || saved.Effort != "medium" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("unsafe shrink or lost independent change", err, visibleLines(u.conversation()))
	}
}

func TestLateSettingAfterInterrupt(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.userShell("!!printf done")
	done := nextShellEvent(t, u)
	u.submit("keep this")
	u.key(termui.Esc)
	u.key(termui.Faster)
	done.done()
	saved, err := u.s.Config()
	if err != nil || saved.Speed() != "fast" || u.c.Speed() != "fast" || u.pendingSettings != nil || u.busy() || u.editor.Text != "keep this" {
		t.Fatal("didn't settle the late change independently of the prompt", err)
	}
}

func TestMidTurnModelSwitchKeepsSelectedSpeed(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/speed fast")
	u.submit("first")
	if request()["service_tier"] != "fast" {
		t.Fatal("missing initial tier")
	}
	u.key(termui.Slower)
	u.key("\x1bp")
	u.key(termui.Paste + config.PersistentModel)
	u.key(termui.Enter)
	u.submit("/effort medium")
	u.submit("extra input")
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	next := request()
	input := obj.Compact(next["input"])
	if next["model"] != config.PersistentModel || next["service_tier"] != "default" || next.Get("reasoning")["effort"] != "medium" || !strings.Contains(input, "extra input") || !strings.Contains(input, "function_call_output") {
		t.Fatal("model switch restored the wrong tier or lost input", next["model"], next["service_tier"], next["reasoning"], input)
	}
	reply(model.Assistant(config.Responses, "finished"), 180)
	finishImageTurn(t, u)
	if u.c.Model != config.PersistentModel || u.c.Speed() != "standard" || u.pendingSettings != nil {
		t.Fatal(u.footer())
	}
}

func TestPendingEffortPreviewOnNarrowTerminal(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.key(termui.Lower)
	for width, marker := range map[int]string{40: "…", 50: "pending"} {
		line := ansi.Strip(u.footerWidth(width))
		if !strings.Contains(line, marker) || !strings.Contains(line, "◑") || ansi.StringWidth(line) > width {
			t.Errorf("missing pending medium effort at %d: %q", width, line)
		}
	}
}

func TestRejectedSwitchInvalidatesOpenPicker(t *testing.T) {
	for _, cmd := range []string{"/speed", "/window", "/effort"} {
		t.Run(cmd[1:], func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model " + config.PersistentModel + " high")
			u.submit("/window maximum")
			u.submit("first")
			request()
			u.submit("/model gpt-6.2-sol low")
			u.submit("/window default")
			u.editor.Set("draft")
			u.submit(cmd)
			if u.panel == nil {
				t.Fatal("missing picker")
			}
			if cmd == "/speed" {
				u.key(termui.Faster)
			}
			reply(model.Assistant(config.Responses, "finished"), 490000)
			finishImageTurn(t, u)
			u.key(termui.Enter)
			u.finishLevelSave()
			if u.c.Model != config.PersistentModel || u.c.Speed() != "standard" || u.c.Effort != "high" || u.c.Window != 872000 || u.editor.Text != "draft" || !strings.Contains(u.flash, "Model changed") {
				t.Fatal("confirmed stale picker", u.footer(), u.editor.Text)
			}
		})
	}
}

func TestMidTurnResumedModelOverride(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.opts.flags = Item{"model": config.PersistentModel, "speed": "fast", "reasoning_effort": "low"}
	u.open(u.s, false, true)
	u.submit("first")
	if first := request(); first["model"] != config.PersistentModel || first["service_tier"] != "fast" {
		t.Fatal("missing startup overrides")
	}
	if saved, err := u.s.Config(); err != nil || saved.Model != config.DefaultModel {
		t.Fatal("saved a temporary startup model", saved.Model, err)
	}
	u.submit("/speed standard")
	u.submit("/window maximum")
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	next := request()
	if next["service_tier"] != "default" || next.Get("reasoning")["effort"] != "low" {
		t.Fatal("lost speed edit or startup effort", next["service_tier"], next["reasoning"])
	}
	if saved, err := u.s.Config(); err != nil || saved.Model != config.PersistentModel || saved.Window != 872000 || saved.Tier != "default" || saved.Effort != "high" {
		t.Fatal("didn't save only the explicitly edited levels", saved.Model, saved.Window, saved.Tier, saved.Effort, err)
	}
	u.submit("/effort medium")
	reply(model.Assistant(config.Responses, "finished"), 180)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Effort != "medium" {
		t.Fatal(saved.Effort, err)
	}
}

func TestRejectedSwitchPreservesDowngrade(t *testing.T) {
	for _, modelID := range []string{config.PersistentModel, "gpt-6.2-sol"} {
		t.Run(modelID, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model " + config.PersistentModel + " high")
			u.submit("/window maximum")
			u.submit("/speed fast")
			u.submit("first")
			if request()["service_tier"] != "fast" {
				t.Fatal("expected Fast")
			}
			if modelID == config.PersistentModel {
				u.submit("/model " + modelID + " low")
				u.submit("/speed standard")
				u.submit("/window extended")
			} else {
				u.submit("/speed standard")
				u.submit("/model " + modelID + " low")
				u.submit("/window default")
			}
			u.submit("hold if rejected")
			reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 490000)
			next := request()
			if next["service_tier"] != "default" || next["model"] != config.PersistentModel {
				t.Fatal("wrong continuation after rejection", next["model"], next["service_tier"])
			}
			reply(model.Assistant(config.Responses, "finished"), 490100)
			finishImageTurn(t, u)
			if strings.Contains(obj.Compact(next["input"]), "hold if rejected") || u.editor.Text != "hold if rejected" {
				t.Fatal("released input behind rejected settings", u.editor.Text)
			}
			saved, err := u.s.Config()
			if err != nil || saved.Model != config.PersistentModel || saved.Window != 872000 || saved.Speed() != "standard" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
				t.Fatal("incorrect rollback", saved.Model, saved.Window, saved.Speed(), err)
			}
		})
	}
}

func TestFailedSwitchRestoresQueuedFollowUp(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	u.submit("/model gpt-6.2-sol")
	u.submit("/window default")
	u.submit("for Sol only")
	reply(model.Assistant(config.Responses, "finished"), 490000)
	finishImageTurn(t, u)
	if u.editor.Text != "for Sol only" || u.s.State.Calls != 1 {
		t.Fatal("sent the follow-up with the wrong model", u.editor.Text, u.s.State.Calls)
	}
}

func TestPendingWindowSurvivesModelSelection(t *testing.T) {
	for _, modelID := range []string{config.PersistentModel, "gpt-6.2-sol"} {
		t.Run(modelID, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model " + config.PersistentModel)
			u.submit("/window default")
			u.submit("first")
			request()
			u.submit("/window maximum")
			u.submit("/model " + modelID + " low")
			reply(model.Assistant(config.Responses, "finished"), 100)
			finishImageTurn(t, u)
			if u.c.Model != modelID || u.c.Effort != "low" {
				t.Fatal("lost model selection", u.footer())
			}
			u.submit("/new")
			if modelID != config.PersistentModel {
				u.submit("/model " + config.PersistentModel)
			}
			if u.c.Window != 872000 {
				t.Fatal("lost the personal window preference", u.c.Window)
			}
		})
	}
}

func TestSupersededModelDoesNotChangePreviewedTier(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.submit("/speed fast")
	u.finishLevelSave()
	u.cancel = func() {}
	u.submit("/model " + config.PersistentModel)
	u.submit("/speed standard")
	u.submit("/model " + config.DefaultModel)
	if u.c.Speed() != "fast" {
		t.Fatal("intermediate model's tier changed the active model preview")
	}
	u.submit("/model " + config.PersistentModel)
	if u.c.Speed() != "standard" {
		t.Fatal("lost the target's explicit speed")
	}
	u.cancel = nil
	u.finishWork(nil, false)
	if u.c.Model != config.PersistentModel || u.c.Speed() != "standard" {
		t.Fatal("applied different settings than previewed")
	}
}
