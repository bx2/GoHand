package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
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
	u := windowModelApp(t, srv.URL, config.DefaultModel)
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
		u.screen.Width = width
		line := ansi.Strip(u.footer())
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
			if u.c.Model != config.DefaultModel {
				t.Fatal("switch changed the model for new sessions", u.c.Model)
			}
			u.submit("/model " + config.PersistentModel)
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

func TestFollowUpDuringRejectedPreview(t *testing.T) {
	for _, retract := range []bool{false, true} {
		name := "late message"
		if retract {
			name = "replacement after recall"
		}
		t.Run(name, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model " + config.PersistentModel)
			u.submit("/window maximum")
			u.submit("first")
			request()
			u.submit("/model gpt-6.2-sol")
			u.submit("/window default")
			if retract {
				u.submit("for Sol only")
			}
			tool := func(id string) Item {
				return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
			}
			reply(tool("a"), 490000)
			if req := request(); req["model"] != config.PersistentModel {
				t.Fatal("expected switch to be rejected")
			}
			// The worker rejected the switch, but the terminal hasn't seen it yet.
			if !retract {
				u.submit("for Sol only")
				reply(tool("b"), 490100)
				if req := request(); strings.Contains(obj.Compact(req["input"]), "for Sol only") {
					t.Fatal("sent a message before the terminal learned of the rejection")
				}
				reply(model.Assistant(config.Responses, "finished"), 490200)
				finishImageTurn(t, u)
				if u.editor.Text != "for Sol only" {
					t.Fatal("did not return rejected follow-up", u.editor.Text)
				}
				return
			}
			for u.pendingSettings != nil {
				ev := nextShellEvent(t, u)
				u.observe(ev.kind, ev.data)
			}
			if lines := visibleLines(u.progress(time.Now())); !strings.Contains(lines, "held") || strings.Contains(lines, "at the next step") {
				t.Error("rejected prompt still shown as ready to send", lines)
			}
			u.key(termui.Up)
			if u.editor.Text != "for Sol only" {
				t.Fatal("could not retract rejected draft")
			}
			u.editor.Set("")
			u.submit("/effort medium")
			u.submit("replacement")
			reply(model.Assistant(config.Responses, "finished"), 490100)
			for {
				ev := nextShellEvent(t, u)
				if ev.done != nil {
					ev.done()
					break
				}
				u.observe(ev.kind, ev.data)
			}
			if !u.busy() {
				t.Fatal("a retracted draft blocked its replacement")
			}
			next := request()
			input := obj.Compact(next["input"])
			if !strings.Contains(input, "replacement") || strings.Contains(input, "for Sol only") || next.Get("reasoning")["effort"] != "medium" {
				t.Fatal("sent the wrong replacement or settings")
			}
			reply(model.Assistant(config.Responses, "ok"), 490200)
			finishImageTurn(t, u)
		})
	}
}

func TestEmptyReplyRetriesKeepSettings(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	first := request()
	u.submit("/model " + config.PersistentModel + " low")
	u.submit("/speed fast")
	u.submit("after retry")
	for range 2 {
		reply(model.Assistant(config.Responses, ""), 100)
		retry := request()
		if retry["model"] != first["model"] || retry["service_tier"] != first["service_tier"] || retry.Get("reasoning")["effort"] != first.Get("reasoning")["effort"] || strings.Contains(obj.Compact(retry["input"]), "after retry") {
			t.Fatal("retry consumed pending input or settings", retry["model"], retry["service_tier"])
		}
	}
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	next := request()
	if next["model"] != config.PersistentModel || next["service_tier"] != "fast" || next.Get("reasoning")["effort"] != "low" || !strings.Contains(obj.Compact(next["input"]), "after retry") {
		t.Fatal("real continuation missed pending input or settings")
	}
	reply(model.Assistant(config.Responses, "ok"), 200)
	finishImageTurn(t, u)
}

func TestRejectedWindowKeepsAcceptedModelInSession(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window extended")
	u.submit("first")
	request()
	u.submit("/window default")
	u.submit("/model gpt-6.2-sol")
	reply(model.Assistant(config.Responses, "finished"), 300000)
	finishImageTurn(t, u)
	if u.c.Model != "gpt-6.2-sol" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("expected a rejected window and accepted model", u.footer())
	}
	u.open(u.s, false, false)
	if u.c.Model != "gpt-6.2-sol" {
		t.Fatal("lost the accepted model on resume", u.c.Model)
	}
	u.submit("/new")
	if u.c.Model != config.DefaultModel {
		t.Fatal("switch changed the default model", u.c.Model)
	}
}

func TestReselectTemporaryModelWhileBusy(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.opts.flags = Item{"model": config.PersistentModel, "speed": "fast", "reasoning_effort": "low"}
	u.open(u.s, false, true)
	u.submit("first")
	request()
	u.submit("/model " + config.PersistentModel)
	reply(model.Assistant(config.Responses, "finished"), 100)
	finishImageTurn(t, u)
	u.open(u.s, false, false)
	if u.c.Model != config.PersistentModel || u.c.Speed() != "standard" || u.c.Effort != "high" {
		t.Fatal("did not persist just the model", u.c.Model, u.c.Speed(), u.c.Effort)
	}
}

func TestSwitchBackBeforeAcknowledgement(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	first := request()
	u.submit("/model gpt-6.2-sol")
	u.submit("/speed fast")
	tool := func(id string) Item {
		return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
	}
	reply(tool("a"), 100)
	if req := request(); req["model"] != "gpt-6.2-sol" || req["service_tier"] != "fast" {
		t.Fatal("first batch not applied")
	}
	// No UI events processed: the first batch is committed but still shown
	// as pending. The next selection must use its updated session defaults.
	u.submit("/model " + first.String("model"))
	preview := u.c
	if preview.Speed() != "fast" || !strings.Contains(ansi.Strip(u.footer()), "⚡") {
		t.Fatal("preview hid a committed paid tier", u.footer())
	}
	reply(tool("b"), 200)
	next := request()
	if next["model"] != preview.Model || next["service_tier"] != preview.Tier {
		t.Fatal("request disagrees with preview", next["model"], next["service_tier"])
	}
	reply(model.Assistant(config.Responses, "finished"), 300)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Model != preview.Model || saved.Tier != preview.Tier {
		t.Fatal("saved config disagrees with preview", saved.Model, saved.Tier, err)
	}
}

func TestSwitchDoesNotSaveTemporaryTier(t *testing.T) {
	for _, modelID := range []string{config.DefaultModel, config.PersistentModel} {
		t.Run(modelID, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.opts.flags = Item{"model": "gpt-6.2-sol", "speed": "fast", "reasoning_effort": "low"}
			u.open(u.s, false, true)
			u.submit("first")
			if req := request(); req["service_tier"] != "fast" {
				t.Fatal("missing temporary speed")
			}
			u.submit("/model " + modelID)
			reply(model.Assistant(config.Responses, "finished"), 100)
			finishImageTurn(t, u)
			if u.c.Model != modelID || u.c.Speed() != "fast" {
				t.Fatal("lost runtime selection", u.c.Model, u.c.Speed())
			}
			u.open(u.s, false, false)
			if u.c.Model != modelID || u.c.Speed() != "standard" || u.c.Effort != "high" {
				t.Fatal("resumed with a temporary override", u.c.Model, u.c.Speed(), u.c.Effort)
			}
			u.submit("/new")
			if u.c.Model != "gpt-6.2-sol" || u.c.Speed() != "standard" || u.c.Effort != "high" {
				t.Fatal("expected only the startup model in the new session", u.c.Model, u.c.Speed(), u.c.Effort)
			}
		})
	}
}

func TestReselectAfterAnotherWriter(t *testing.T) {
	u, request, reply := settingsApp(t)
	other := u.c
	if err := other.SetModel("gpt-6.2-sol"); err != nil {
		t.Fatal(err)
	}
	if err := u.s.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	u.submit("first")
	request()
	u.submit("/model " + config.DefaultModel)
	reply(model.Assistant(config.Responses, "finished"), 100)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Model != config.DefaultModel {
		t.Fatal("did not persist explicit reselection", saved.Model, err)
	}
}

func TestRestoreUnexpandedPromptOnRejection(t *testing.T) {
	u, request, reply := settingsApp(t)
	if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("commands", "literal.md"), []byte("!pwd"), 0600); err != nil {
		t.Fatal(err)
	}
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	u.submit("/window default")
	u.submit("/literal")
	if len(u.queued) != 1 || u.queued[0].Text != "!pwd" {
		t.Fatal("fixture did not expand the custom prompt")
	}
	reply(model.Assistant(config.Responses, "finished"), 490000)
	finishImageTurn(t, u)
	if u.editor.Text != "/literal" {
		t.Fatal("restored prompt as executable input", u.editor.Text)
	}
}

func TestModelDiscoveryCannotReopenPicker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(Item{"data": []Item{{"id": config.DefaultModel}}})
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	u.modelPicker()
	done := nextShellEvent(t, u)
	u.modelPicker()
	u.key(termui.Enter)
	done.done()
	if u.panel != nil || u.c.Model != config.DefaultModel {
		t.Fatal("discovery reopened a newer picker after confirmation")
	}
}

func TestPickerConfirmedAfterTurnKeepsTemporaryTierTemporary(t *testing.T) {
	for _, picker := range []string{"/model", "/window"} {
		t.Run(picker, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			if picker == "/window" {
				u.submit("/model " + config.PersistentModel)
			}
			u.opts.flags = Item{"speed": "fast", "reasoning_effort": "low"}
			u.open(u.s, false, true)
			u.submit("first")
			if req := request(); req["service_tier"] != "fast" {
				t.Fatal("missing temporary speed")
			}
			u.submit(picker)
			if picker == "/model" {
				u.panel.Input.Set("gpt-6.2-sol")
				u.panel.Index = 0
			} else {
				u.key(termui.Larger)
			}
			reply(model.Assistant(config.Responses, "finished"), 100)
			finishImageTurn(t, u)
			u.key(termui.Enter)
			if u.c.Speed() != "fast" || picker == "/model" && u.c.Model != "gpt-6.2-sol" || picker == "/window" && u.c.WindowName() != "extended" {
				t.Fatal("wrong live settings", u.c.Model, u.c.WindowName(), u.c.Speed())
			}
			selected := u.c
			u.open(u.s, false, false)
			if u.c.Model != selected.Model || u.c.Window != selected.Window || u.c.Speed() != "standard" || u.c.Effort != "high" {
				t.Fatal("saved more than the confirmed selection", u.c.Model, u.c.Window, u.c.Speed(), u.c.Effort)
			}
		})
	}
}

func TestSwitchChecksBudgetWithoutPresets(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	u.submit("/model gpt-5.4-mini")
	if len(u.c.Windows()) != 0 || u.c.Window != 272000 {
		t.Fatal("expected a known smaller window without presets")
	}
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 260000)
	if req := request(); req["model"] != config.DefaultModel || len(req.Objects("tools")) == 0 {
		t.Fatal("unexpected model switch or paid compaction", req["model"])
	}
	reply(model.Assistant(config.Responses, "finished"), 260100)
	finishImageTurn(t, u)
	if u.c.Model != config.DefaultModel || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("missing budget rejection", u.c.Model)
	}
}

func TestRejectedDraftsNeedSeparateConfirmation(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	u.submit("/window default")
	if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("commands", "task.md"), []byte("summarize the pending changes"), 0600); err != nil {
		t.Fatal(err)
	}
	u.submit("/task")
	u.submit("/init")
	first, second := u.queued[0].Text, u.queued[1].Text
	u.key(termui.Paste + "/qui")
	if len(u.menu) == 0 {
		t.Fatal("expected pending slash completion")
	}
	reply(model.Assistant(config.Responses, "finished"), 490000)
	finishImageTurn(t, u)
	rows, _, _ := u.bottom()
	if len(u.menu) != 0 || u.editor.Text != "/task" || !strings.Contains(visibleLines(rows), "2 more unsent") {
		t.Fatal("lost draft boundaries or stale menu", u.editor.Text, u.menu, visibleLines(rows))
	}
	u.afterLevelPaint() // The rejection is visible before the next key.
	u.key(termui.Enter)
	if u.quitting || !u.busy() || u.editor.Text != "/init" {
		t.Fatal("autocomplete replaced a restored draft", u.editor.Text)
	}
	input := obj.Compact(request()["input"])
	if !strings.Contains(input, strings.Trim(obj.Compact(first), `"`)) || strings.Contains(input, strings.Trim(obj.Compact(second), `"`)) {
		t.Fatal("did not submit exactly the first expanded prompt")
	}
	reply(model.Assistant(config.Responses, "finished"), 490100)
	finishImageTurn(t, u)
	u.key(termui.Enter)
	if !u.busy() || u.editor.Text != "/qui" || len(u.recovered) != 0 {
		t.Fatal("did not keep the unfinished text separate", u.editor.Text)
	}
	if input = obj.Compact(request()["input"]); !strings.Contains(input, strings.Trim(obj.Compact(second), `"`)) || strings.Contains(input, "/qui") {
		t.Fatal("lost second prompt or sent unfinished text")
	}
	reply(model.Assistant(config.Responses, "finished"), 490200)
	finishImageTurn(t, u)
}

func TestResumeModelChecksEffectiveBudget(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	reply(model.Assistant(config.Responses, "finished"), 260000)
	finishImageTurn(t, u)
	for _, modelID := range []string{"gpt-5.4-mini", "gpt-6.2-sol"} {
		o := u.opts
		o.flags = Item{"model": modelID}
		c, err := o.resolved(u.s)
		if err != nil {
			t.Fatal(err)
		}
		if modelID == "gpt-6.2-sol" {
			// Same window size, but a larger output reservation.
			c.Window = u.c.Window
			c.Compaction = Item{"reserve_tokens": 245000}
		}
		if _, err := o.start(u.s, c); err == nil || !strings.Contains(err.Error(), "/compact") {
			t.Fatal(modelID, "accepted a smaller usable window on resume", err)
		}
	}
	if saved, err := u.s.Config(); err != nil || saved.Model != config.DefaultModel {
		t.Fatal("rejected override changed the saved session", err, saved.Model)
	}
}

func TestEmptyReplyDefersFreshInputWithoutSettings(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	u.submit("wait for next step")
	reply(model.Assistant(config.Responses, ""), 100)
	if strings.Contains(obj.Compact(request()["input"]), "wait for next step") {
		t.Fatal("retry consumed unbudgeted input")
	}
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	if strings.Count(obj.Compact(request()["input"]), "wait for next step") != 1 {
		t.Fatal("follow-up didn't reach the next logical step exactly once")
	}
	reply(model.Assistant(config.Responses, "finished"), 200)
	finishImageTurn(t, u)
}

func TestModelPickerCannotCrossProviders(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.modelPicker()
	u.panel.Input.Set(config.PersistentModel)
	u.panel.Index = 0
	u.cancel = nil
	u.finishWork(nil, false)
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	u.setModel("openrouter:" + config.RouterModel)
	if u.c.Provider != config.Chat || u.panel == nil {
		t.Fatal("expected to change providers while the picker was open")
	}
	u.key(termui.Enter)
	saved, err := u.s.Config()
	if err != nil || saved.Model != config.RouterModel || u.c.Model != config.RouterModel || !strings.Contains(u.flash, "reopen") {
		t.Fatal("accepted a stale model across endpoints", err, u.c.Model, saved.Model, u.flash)
	}
}

func TestOverridePromotionRechecksAfterAnotherWriter(t *testing.T) {
	u, request, reply := settingsApp(t)
	other, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	u.opts.flags = Item{"model": "gpt-5.4-mini"}
	u.open(u.s, false, true)
	if u.c.Model != "gpt-5.4-mini" {
		t.Fatal("could not resume on smaller model")
	}
	out := make(chan agent.Outcome, 1)
	go func() { out <- other.Submit(t.Context(), agent.Message{Text: "another writer"}, false) }()
	request()
	reply(model.Assistant(config.Responses, "finished"), 260000)
	if result := <-out; !result.OK() {
		t.Fatal(result)
	}
	u.submit("/effort low")
	u.finishLevelSave()
	saved, err := u.s.Config()
	if err != nil || saved.Model != config.DefaultModel || u.c.Effort == "low" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("promoted undersized temporary model", saved.Model, u.c.Effort, err)
	}
}

func TestSavingWalletRestoresQueuedPrompts(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.submit("/model " + config.PersistentModel)
	u.submit("for original provider only")
	u.submit("second draft")
	u.foreground = foreground{}
	u.finishWork(func() queueAction { return u.walletChanged(services[2].save("test-key", false)) }, false)
	if u.c.Provider != config.Responses || u.busy() || u.editor.Text != "for original provider only" || len(u.recovered) != 1 || u.recovered[0].text != "second draft" {
		t.Fatal("login did not preserve both drafts", u.c.Provider, u.busy(), u.editor.Text, u.recovered)
	}
}

func TestFailedDowngradeRebasesEffortPreview(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/speed fast")
	u.submit("first")
	request()
	u.submit("/speed standard")
	path := u.s.File("config.json")
	if err := os.Rename(path, path+".unavailable"); err != nil {
		t.Fatal(err)
	}
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
	if next := request(); next["service_tier"] != "fast" {
		t.Fatal("expected the downgrade to fail")
	}
	if err := os.Rename(path+".unavailable", path); err != nil {
		t.Fatal(err)
	}
	// The worker has taken the downgrade but the UI has not seen its error.
	u.submit("/effort low")
	for {
		ev := nextShellEvent(t, u)
		u.observe(ev.kind, ev.data)
		if ev.kind == "settings" {
			break
		}
	}
	if u.c.Speed() != "fast" || u.c.Effort != "low" || u.pendingSettings == nil {
		t.Fatal("stale preview retained a failed downgrade", u.c.Speed(), u.c.Effort)
	}
	u.submit("confirm before sending")
	reply(model.Assistant(config.Responses, "finished"), 200)
	finishImageTurn(t, u)
	if u.c.Speed() != "fast" || u.c.Effort != "low" || u.pendingSettings != nil || u.editor.Text != "confirm before sending" {
		t.Fatal("expected the independent effort edit and an unsent prompt", u.c.Speed(), u.c.Effort, u.editor.Text)
	}
}

func TestInterruptPreservesRecoveredDraftBoundaries(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	u.submit("/window default")
	for _, prompt := range []string{"one", "two", "three"} {
		u.submit(prompt)
	}
	reply(model.Assistant(config.Responses, "finished"), 490000)
	finishImageTurn(t, u)
	u.afterLevelPaint() // The rejection is visible before the next key.
	u.key(termui.Enter)
	request()
	u.key(termui.Enter)
	if u.editor.Text != "three" {
		t.Fatal("expected final draft", u.editor.Text)
	}
	u.key(termui.Esc)
	reply(model.Assistant(config.Responses, "stopped"), 490100)
	finishImageTurn(t, u)
	if u.editor.Text != "two" || len(u.recovered) != 1 || u.recovered[0].text != "three" {
		t.Fatal("interruption merged recovered drafts", u.editor.Text, u.recovered)
	}
}

func TestDelayedRejectionAfterSuccessfulSwitch(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("/speed fast")
	u.submit("first")
	request()
	tool := func(id string) Item {
		return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
	}
	u.submit("/window default")
	reply(tool("a"), 300000)
	if next := request(); next["model"] != config.PersistentModel || next["service_tier"] != "fast" {
		t.Fatal("expected rejection on the original model")
	}
	u.submit("/model gpt-6.2-sol high")
	reply(tool("b"), 300100)
	if next := request(); next["model"] != "gpt-6.2-sol" || next["service_tier"] != "fast" {
		t.Fatal("switch did not commit")
	}
	// Both worker results are in flight. Neither can replace these edits.
	u.submit("/speed standard")
	u.submit("/effort low")
	for seen := 0; seen < 2; {
		ev := nextShellEvent(t, u)
		u.observe(ev.kind, ev.data)
		if ev.kind == "settings" {
			seen++
			if u.pendingSettings == nil || u.c.Model != "gpt-6.2-sol" || u.c.Speed() != "standard" || u.c.Effort != "low" || strings.Contains(u.flash, "high") {
				t.Fatal("old acknowledgement replaced the new selection", seen, u.footer(), u.flash)
			}
		}
	}
	// The pending batch must also have inherited the actual window for Astra,
	// not the rejected shrink that was still visible when selecting Sol.
	u.submit("/model " + config.PersistentModel)
	if u.c.Window != 872000 {
		t.Fatal("inherited rejected context window", u.c.Window)
	}
	u.submit("/model gpt-6.2-sol")
	reply(tool("c"), 300200)
	if next := request(); next["model"] != "gpt-6.2-sol" || next["service_tier"] != "default" || next.Get("reasoning")["effort"] != "low" {
		t.Fatal("lost the downgrade or effort", next["model"], next["service_tier"], next["reasoning"])
	}
	reply(model.Assistant(config.Responses, "finished"), 300300)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Speed() != "standard" || saved.Effort != "low" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("expected saved downgrade and an earlier rejection", saved.Speed(), saved.Effort, err)
	}
}

func TestRejectedWindowKeepsPreviewedEffort(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model gpt-6.2-sol max")
	u.submit("first")
	if first := request(); first.Get("reasoning")["effort"] != "max" {
		t.Fatal("expected max effort on Sol")
	}
	u.submit("/window default")
	u.submit("/model gpt-6.2-astra")
	if u.c.Effort != "high" {
		t.Fatal("expected default effort in preview", u.c.Effort)
	}
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 490000)
	if next := request(); next["model"] != u.c.Model || next.Get("reasoning")["effort"] != u.c.Effort {
		t.Fatal("request differs from preview after window rejection", next["model"], next["reasoning"])
	}
	reply(model.Assistant(config.Responses, "finished"), 490100)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Effort != "high" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("expected a rejected window and saved preview effort", saved.Effort, err)
	}
}

func TestInterruptAfterRequeuingAllRecoveredDrafts(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.reviewingDraft = true
	u.editor.Set("one")
	u.recovered = []editorDraft{{text: "two"}}
	u.key(termui.Enter)
	u.key(termui.Enter)
	if u.editor.Text != "" || len(u.queued) != 2 || u.reviewingDraft {
		t.Fatal("expected two requeued drafts")
	}
	u.finishWork(nil, true)
	if u.editor.Text != "one" || len(u.recovered) != 1 || u.recovered[0].text != "two" {
		t.Fatal("interruption merged submitted drafts", u.editor.Text, u.recovered)
	}
}

func TestDelayedRejectionScopesNewBatch(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		intermediate, acknowledge bool
	}{
		{"return to original model", false, false},
		{"superseded paid edit", true, false},
		{"superseded paid edit after acknowledgment", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model gpt-6.1-sol high")
			u.submit("first")
			request()
			u.submit("/model gpt-5.4-mini low")
			tool := func(id string) Item {
				return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
			}
			reply(tool("a"), 260000)
			if next := request(); next["model"] != "gpt-6.1-sol" || u.c.Model != "gpt-5.4-mini" {
				t.Fatal("expected switch rejection with UI still behind")
			}
			u.submit("/model gpt-6.1-sol")
			if tc.intermediate {
				u.submit("/speed fast")
				u.submit("/model gpt-6.2-sol")
			}
			if tc.acknowledge {
				for {
					ev := nextShellEvent(t, u)
					u.observe(ev.kind, ev.data)
					if ev.kind == "settings" {
						break
					}
				}
			}
			if u.c.Speed() != "standard" || u.c.Effort != "high" {
				t.Fatal("preview inherited superseded settings", u.c.Speed(), u.c.Effort)
			}
			reply(tool("b"), 260100)
			if next := request(); next["model"] != u.c.Model || next["service_tier"] != nil || next.Get("reasoning")["effort"] != u.c.Effort {
				t.Fatal("unexpected continuation", next["model"], next["service_tier"], next["reasoning"])
			}
			reply(model.Assistant(config.Responses, "finished"), 260200)
			finishImageTurn(t, u)
			if saved, err := u.s.Config(); err != nil || saved.Model != u.c.Model || saved.Speed() != "standard" || saved.Effort != u.c.Effort {
				t.Fatal("saved superseded settings", saved.Model, saved.Speed(), saved.Effort, err)
			}
		})
	}
}

func TestInterruptAfterRecallingRejectedDraft(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	u.submit("/model gpt-5.4-mini")
	u.submit("follow-up")
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 260000)
	request()
	for u.pendingSettings != nil {
		ev := nextShellEvent(t, u)
		u.observe(ev.kind, ev.data)
	}
	u.afterLevelPaint() // The rejection is visible before the next key.
	u.key(termui.Up)
	u.key(termui.Enter)
	u.editor.Set("unfinished")
	u.key(termui.Esc)
	reply(model.Assistant(config.Responses, "stopped"), 260100)
	finishImageTurn(t, u)
	if u.editor.Text != "follow-up" || len(u.recovered) != 1 || u.recovered[0].text != "unfinished" {
		t.Fatal("merged unfinished input into recalled prompt", u.editor.Text, u.recovered)
	}
}

func TestDelayedRejectionStillHonorsActiveDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial any
	}{
		{"fast", "fast"},
		{"provider default", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/model gpt-6.1-sol")
			if tc.initial != nil {
				u.submit("/speed fast")
			}
			u.submit("first")
			request()
			u.submit("/model gpt-5.4-mini")
			tool := func(id string) Item {
				return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
			}
			reply(tool("a"), 300000)
			if next := request(); next["model"] != "gpt-6.1-sol" || next["service_tier"] != tc.initial {
				t.Fatal("expected switch rejection without changing speed")
			}
			u.submit("/model gpt-6.1-sol")
			u.submit("/speed standard")
			u.submit("/model " + config.PersistentModel)
			u.submit("/window default")
			reply(tool("b"), 300100)
			if next := request(); next["model"] != "gpt-6.1-sol" || next["service_tier"] != "default" {
				t.Fatal("lost downgrade on second rejected switch", next["model"], next["service_tier"])
			}
			reply(model.Assistant(config.Responses, "finished"), 300200)
			finishImageTurn(t, u)
			if saved, err := u.s.Config(); err != nil || saved.Tier != "default" {
				t.Fatal("explicit Standard not persisted", saved.Tier, err)
			}
		})
	}
}

func TestResumeBudgetIncludesReplyAfterMeasuredPrefix(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model gpt-6.1-sol")
	u.submit("first")
	request()
	reply(model.Assistant(config.Responses, strings.Repeat("a", 1000)), 255600)
	finishImageTurn(t, u)
	// The input alone fits Mini's 255616-token budget. Its reply does not.
	u.submit("/model gpt-5.4-mini")
	if u.c.Model != "gpt-6.1-sol" || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("expected the direct switch to fail")
	}
	o := u.opts
	o.flags = Item{"model": "gpt-5.4-mini"}
	c, err := o.resolved(u.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.start(u.s, c); err == nil || !strings.Contains(err.Error(), "/compact") {
		t.Fatal("resume lost the unmeasured reply", err)
	}
}

func TestOneRecoveredDraftPerTerminalRead(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.reviewingDraft = true
	u.editor.Set("visible")
	u.recovered = []editorDraft{{text: "unseen"}, {text: "!pwd"}}
	u.handleKeys([]string{termui.Enter, termui.Enter})
	if len(u.queued) != 1 || u.editor.Text != "unseen" {
		t.Fatal("submitted an unseen draft", len(u.queued), u.editor.Text)
	}
	u.handleKeys([]string{termui.Enter, termui.Enter})
	if len(u.queued) != 2 || u.editor.Text != "!pwd" {
		t.Fatal("submitted an unseen command", len(u.queued), u.editor.Text)
	}
}

func TestPendingSpeedAlongsideSuggestions(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 90, 24
	u.cancel = func() {}
	u.handleKeys([]string{"/", termui.Faster})
	rows, _, _ := u.bottom()
	if text := visibleLines(rows); len(u.menu) == 0 || !strings.Contains(text, u.menu[0].Label) || !strings.Contains(text, "pending") || !strings.Contains(text, "⚡") {
		t.Fatal("missing autocomplete or pending speed", text)
	}
}

func TestDelayedShellFinishesDuringIdleLevelSave(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.userShell("!printf 'shared-%s' 'result'")
	shell := nextShellEvent(t, u)
	u.cancel = nil
	u.key(termui.Faster)
	shell.done()
	if u.levelSave != nil || !strings.Contains(obj.Compact(u.a.Items()), "shared-result") {
		t.Fatal("shell completion did not settle the idle save and share its output")
	}
	if saved, err := u.s.Config(); err != nil || saved.Speed() != "fast" {
		t.Fatal("lost idle speed selection", saved.Speed(), err)
	}
}

func TestRecoveredDraftHistoryNeedsConfirmation(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.history = []string{"first", "second"}
	u.historyAt = len(u.history)
	u.reviewingDraft = true
	u.editor.Set("first")
	u.recovered = []editorDraft{{text: "second"}}
	u.handleKeys([]string{termui.Up, termui.Enter})
	if len(u.queued) != 0 || u.editor.Text != "second" || len(u.recovered) != 1 {
		t.Fatal("submitted an unseen history item", len(u.queued), u.editor.Text, u.recovered)
	}
	u.handleKeys([]string{termui.Down, termui.Enter})
	if len(u.queued) != 0 || u.editor.Text != "first" {
		t.Fatal("did not preserve the first draft", u.editor.Text)
	}
	u.handleKeys([]string{termui.Enter})
	if len(u.queued) != 1 || u.queued[0].Text != "first" || u.editor.Text != "second" {
		t.Fatal("expected separate confirmations after recall")
	}
}

func TestRecoveredDraftNeedsVisibleCompletion(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.history = []string{"first"}
	u.historyAt = len(u.history)
	u.reviewingDraft = true
	u.editor.Set("first")
	u.recovered = []editorDraft{{text: "/qui"}}
	u.handleKeys([]string{"\x03"})
	u.handleKeys([]string{termui.Up, termui.Down, termui.Enter})
	if u.quitting || u.editor.Text != "/qui" || len(u.menu) == 0 {
		t.Fatal("accepted an unseen completion", u.quitting, u.editor.Text)
	}
	u.handleKeys([]string{termui.Enter})
	if !u.quitting {
		t.Fatal("did not accept the displayed completion")
	}
}

func TestHistoryPickerCannotOverwriteNewlyRecoveredDraft(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.submit("first")
	u.submit("second")
	u.handleKeys([]string{"\x12"})
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	u.handleKeys([]string{termui.Enter, termui.Enter})
	if u.panel != nil || u.editor.Text != "first" || len(u.recovered) != 1 || u.recovered[0].text != "second" {
		t.Fatal("history overwrote an unseen draft", u.editor.Text, u.recovered)
	}
	u.handleKeys([]string{termui.Enter})
	if len(u.queued) != 1 || u.queued[0].Text != "first" || u.editor.Text != "second" {
		t.Fatal("did not preserve individual review after history recall")
	}
}

func TestRejectionWhileBrowsingHistoryPreservesParkedDraft(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.submit("first")
	u.submit("second")
	u.editor.Set("unfinished")
	u.handleKeys([]string{termui.Up})
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	if u.editor.Text != "first" || len(u.recovered) != 2 || u.recovered[0].text != "second" || u.recovered[1].text != "unfinished" {
		t.Fatal("lost the parked draft or duplicated a history entry", u.editor.Text, u.recovered)
	}
}

func TestRecoveredRecallUsesQueuedHistoryEntry(t *testing.T) {
	for _, key := range []string{termui.Up, "\x10", "\x12"} {
		t.Run(key, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			u.submit("first")
			paste := "!echo example" + strings.Repeat("\n# comment", 20)
			u.key(termui.Paste + paste)
			marker := u.editor.Text
			u.key(termui.Enter)
			u.editor.Set("unfinished")
			u.key(key)
			if key == "\x12" {
				u.key(termui.Enter)
			}
			u.a.AcknowledgeSettings(true)
			u.settleQueue(restoreDraft)
			if u.editor.Text != "first" || len(u.recovered) != 2 || u.recovered[0].text != marker || u.recovered[1].text != "unfinished" {
				t.Fatal("recalled paste became another draft", u.editor.Text, u.recovered)
			}
			u.key(termui.Enter)
			u.key(termui.Enter)
			if len(u.queued) != 2 || u.queued[1].Text != paste+" " || u.editor.Text != "unfinished" {
				t.Fatal("paste was not sent once as literal text", len(u.queued), u.editor.Text)
			}
		})
	}
}

func TestSwitchRejectsOtherWritersUnseenPaidTier(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model gpt-6.1-sol")
	u.submit("/speed standard")
	u.finishLevelSave()
	other := u.c
	if err := other.SetSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	if err := u.s.SaveLevel(other, "service_tier"); err != nil {
		t.Fatal(err)
	}
	u.submit("first")
	request()
	u.submit("/model gpt-6.2-sol")
	u.submit("review first")
	reply(model.Assistant(config.Responses, "finished"), 100)
	finishImageTurn(t, u)
	if u.c.Model != "gpt-6.1-sol" || u.c.Tier != "default" || u.editor.Text != "review first" || !strings.Contains(visibleLines(u.conversation()), "saved speed") {
		t.Fatal("silently switched to a model with a different saved tier", u.c.Model, u.c.Tier, u.editor.Text)
	}
	if saved, err := u.s.Config(); err != nil || saved.Model != "gpt-6.1-sol" || saved.Tier != "fast" {
		t.Fatal("overwrote the other writer", saved.Model, saved.Tier, err)
	}
	u.submit("/speed standard")
	u.submit("/model gpt-6.2-sol")
	if saved, err := u.s.Config(); err != nil || saved.Model != "gpt-6.2-sol" || saved.Tier != "default" {
		t.Fatal("could not resolve conflict explicitly", saved.Model, saved.Tier, err)
	}
}

func TestCollapsedPasteCannotCaptureDraftImage(t *testing.T) {
	for _, key := range []string{termui.Up, "\x12"} {
		t.Run(key, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			paste := "example [Image #1]" + strings.Repeat("\nline", 20)
			u.key(termui.Paste + paste)
			u.key(termui.Enter)
			u.addImage(shotA)
			u.key(key)
			if key == "\x12" {
				u.key(termui.Enter)
			}
			u.key(termui.Enter)
			if len(u.queued) != 2 || u.queued[1].Text != paste+" " || len(u.queued[1].Images) != 0 {
				t.Fatal("recalled paste changed or attached an unsent image")
			}
			// A real screenshot next to the paste still belongs to the prompt.
			u.key(termui.Up)
			u.addImage(shotB)
			u.key(termui.Enter)
			if images := u.queued[1].Images; len(images) != 1 || images[0].String("image_url") != model.DataURL(shotB) {
				t.Fatal("did not attach exactly the visible screenshot")
			}
		})
	}
}

func TestRecallingQueuedScreenshotDoesNotDuplicateDraft(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.editor.Insert("compare with missing.png")
	draft := u.editor.Text
	u.key(termui.Enter)
	u.editor.Set("unfinished")
	u.key(termui.Up)
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	if u.editor.Text != draft || len(u.recovered) != 1 || u.recovered[0].text != "unfinished" {
		t.Fatal("duplicate or missing screenshot prompt", u.editor.Text, u.recovered)
	}
}

func TestWindowShrinkCountsQueuedPrompt(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	u.key(termui.Paste + strings.Repeat("word ", 20000))
	draft := u.editor.Text
	u.key(termui.Enter)
	u.submit("/window default")
	reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 240000)
	next := request()
	if len(next.Objects("tools")) == 0 || strings.Contains(obj.Compact(next["input"]), "word word") {
		t.Fatal("shrink triggered a paid summary or sent an unconfirmed prompt")
	}
	reply(model.Assistant(config.Responses, "finished"), 240100)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || saved.Window != 872000 || u.c.Window != saved.Window || u.editor.Text != draft || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		t.Fatal("shrink not rejected with the draft intact", err, saved.Window, u.c.Window, u.editor.Text)
	}
}

func TestAddingPlanHoldsQueuedPrompts(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.opts.flags["auth"] = "api_key"
	u.opts.settings["model_options"] = Item{
		"codex:" + config.DefaultModel: Item{"service_tier": "priority", "reasoning_effort": "high"},
	}
	u.open(session.Session{}, false, true)
	u.cancel = func() {}
	u.submit("/speed standard")
	u.submit("/effort low")
	u.submit("only on standard")
	u.submit("another draft")
	if u.c.Tier != "default" || u.c.Effort != "low" || u.c.OptionScope != "openai" {
		t.Fatal("unexpected preview", u.c.Tier, u.c.Effort, u.c.OptionScope)
	}
	// Adding a wallet should not select the new paid tier or send drafts.
	seedWalletPlan(t, true)
	u.foreground = foreground{}
	u.finishWork(func() queueAction {
		action := u.walletChanged("connected", nil)
		if action == sendQueued {
			t.Fatal("login would send the prompt under a different selection", u.c.Tier, u.c.Effort)
		}
		return action
	}, false)
	if u.c.OptionScope != "openai" || u.c.Speed() != "standard" || u.c.Effort != "low" || u.busy() || !u.reviewingDraft || u.editor.Text != "only on standard" || len(u.recovered) != 1 || u.recovered[0].text != "another draft" {
		t.Fatal("expected both drafts to need confirmation after login", u.c.OptionScope, u.c.Speed(), u.editor.Text, u.recovered)
	}
}

func TestAuthKeepsStartupModelForNewSession(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.opts.flags["model"] = "gpt-5.4-mini"
	u.open(u.s, false, true)
	finish := u.walletChange()
	if action := finish(services[1].save("test-key", false)); action != restoreDraft {
		t.Fatal("unexpected auth result")
	}
	u.submit("/new")
	if u.c.Model != "gpt-5.4-mini" || u.a.TemporaryModel() {
		t.Fatal("lost the startup model after saving a credential", u.c.Model)
	}
}

func TestLoginPreservesTemporarySpeed(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	u := sessionApp(t, config.OpenAI)
	setAutoWallet(t, u, "OPENAI_API_KEY")
	u.submit("/speed standard")
	u.finishLevelSave()
	u.opts.flags = Item{"speed": "fast", "reasoning_effort": "low"}
	u.open(u.s, false, true)
	finish := u.walletChange()
	seedWalletPlan(t, true)
	if action := finish("connected", nil); action != restoreDraft || u.c.Auth != "api_key" {
		t.Fatal("login did not update credentials")
	}
	u.submit("/model gpt-6.2-sol")
	if u.c.Model != "gpt-6.2-sol" || u.c.Speed() != "fast" {
		t.Fatal("login interfered with the switch", u.c.Model, u.c.Speed())
	}
	if saved, err := u.s.Config(); err != nil || saved.Model != u.c.Model || saved.Auth != "api_key" || saved.Tier != "default" || saved.Effort != "high" {
		t.Fatal("login persisted temporary settings", err, saved.Model, saved.Auth, saved.Tier, saved.Effort)
	}
}

func TestDiscardedHistoryImagesStayPrivate(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.key(termui.Enter)
	u.cancel = nil
	u.finishWork(nil, true)
	u.key("\x03")
	if len(u.editor.Images) != 0 {
		t.Error("discarded screenshot is still active")
	}
	u.cancel = func() {}
	u.key(termui.Paste + "example [Image #1]")
	u.key(termui.Enter)
	if len(u.queued) != 1 || len(u.queued[0].Images) != 0 {
		t.Fatal("unrelated literal text sent a discarded image")
	}
	u.key("\x10")
	u.key("\x10")
	if img := u.compose(u.editor.Text).Images; len(img) != 1 || img[0].String("image_url") != model.DataURL(shotA) {
		t.Fatal("deliberate recall lost the original screenshot")
	}
	u.key("\x0e")
	if len(u.editor.Images) != 0 {
		t.Fatal("leaving history kept a discarded binding live")
	}
}

func TestDiscardedHistoryPasteStaysPrivate(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	secret := "private" + strings.Repeat("\nline", 20)
	u.key(termui.Paste + secret)
	marker := u.editor.Text
	u.addImage(shotA)
	u.key(termui.Enter)
	u.cancel = nil
	u.finishWork(nil, true)
	u.key("\x03")
	if len(u.editor.Images)+len(u.editor.Pastes) != 0 {
		t.Error("discarded draft bindings are still live")
	}
	u.cancel = func() {}
	u.submit("example " + marker)
	if len(u.queued) != 1 || strings.Contains(u.queued[0].Text, "private") {
		t.Fatal("an unrelated marker expanded a discarded draft")
	}
	u.key("\x12")
	if len(u.panel.Choices) != 2 || !strings.Contains(u.panel.Choices[1].Label, "private") {
		t.Fatal("history no longer searches the original paste")
	}
	u.key(termui.Down)
	u.key(termui.Enter)
	msg := u.compose(u.editor.Text)
	if !strings.Contains(msg.Text, secret) || len(msg.Images) != 1 {
		t.Fatal("intentional history recall lost the paste or screenshot")
	}
}

func TestHiddenCommandMarkersNeverCaptureDrafts(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.key(termui.Paste + strings.Repeat("secret\n", 20))
	literal := strings.TrimSpace(u.editor.Text)
	u.key(termui.Enter)
	if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("commands", "example.md"), []byte(literal), 0600); err != nil {
		t.Fatal(err)
	}
	u.submit("/example")
	if len(u.queued) != 2 || u.queued[1].Text != literal || len(u.queued[1].Images) != 0 {
		t.Fatal("command template captured an unrelated paste or image")
	}
}

func TestCommandTemplateAttachesPathsButNotMarkers(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("commands", "compare.md"), []byte("Compare candidate.png and $ARGUMENTS. Example [Image #1]"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"candidate.png": shotA, "baseline.png": shotB} {
		if err := os.WriteFile(filepath.Join(u.c.Dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	u.addImage(shotB)
	u.submit("/compare baseline.png")
	images := u.queued[0].Images
	if len(images) != 2 || images[0].String("image_url") != model.DataURL(shotA) || images[1].String("image_url") != model.DataURL(shotB) {
		t.Fatal("expected only the template and argument files, in order", len(images))
	}
}

func TestBusyModelChoiceStaysOnEndpoint(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	u := sessionApp(t, config.OpenAI)
	setAutoWallet(t, u, "OPENAI_API_KEY")
	u.cancel = func() {}
	u.submit("/model openai:gpt-6.2-sol low")
	u.submit("/model openrouter:vendor/other")
	if u.c.Model != "gpt-6.2-sol" || u.c.Provider != config.Responses || !strings.Contains(u.flash, "between turns") {
		t.Fatal("busy switch crossed providers or lost the previous selection", u.c.Model, u.flash)
	}
	u.cancel = nil
	u.finishWork(nil, false)
	if saved, err := u.s.Config(); err != nil || saved.Model != "gpt-6.2-sol" || saved.Effort != "low" || saved.Base != config.OpenAI {
		t.Fatal("wrong endpoint after queued switch", err, saved.Base, saved.Model, saved.Effort)
	}
}

func TestHistoryCannotBindParkedMarkers(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.key(termui.Paste + strings.Repeat("hidden\n", 20))
	literal := "example " + u.editor.Text
	u.key(termui.Enter)
	u.cancel = nil
	u.finishWork(nil, true)
	u.key("\x03")
	u.editor.Set(literal)
	u.key(termui.Up)
	if msg := u.compose(u.editor.Text); len(msg.Images) != 1 || !strings.Contains(msg.Text, "hidden") {
		t.Fatal("explicit recall lost its own attachments")
	}
	u.key(termui.Down)
	u.cancel = func() {}
	u.key(termui.Enter)
	if len(u.queued) != 1 || len(u.queued[0].Images) != 0 || u.queued[0].Text != literal {
		t.Fatal("parked prompt acquired a recalled image or paste")
	}
}

func TestForegroundShellCountsTowardShrink(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/model " + config.PersistentModel)
	u.submit("/window maximum")
	u.submit("first")
	request()
	reply(model.Assistant(config.Responses, "finished"), 254000)
	finishImageTurn(t, u)
	u.userShell("!printf '%32000s' x")
	done := nextShellEvent(t, u)
	u.submit("/window default")
	u.submit("follow-up")
	done.done()
	if u.busy() || u.editor.Text != "follow-up" || u.c.Window != 872000 {
		u.interrupt()
		t.Fatal("shell output did not protect the queued prompt", u.c.Window, u.editor.Text)
	}
}

func TestRecoveredDraftKeepsBindingsPrivate(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.key(termui.Paste + strings.Repeat("hidden\n", 20))
	literal := "example " + u.editor.Text
	u.key(termui.Enter)
	u.editor.Set(literal)
	u.key("\x10")
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	u.key(termui.Enter)
	u.key(termui.Enter)
	if len(u.queued) != 2 || len(u.queued[0].Images) != 1 || !strings.Contains(u.queued[0].Text, "hidden") || len(u.queued[1].Images) != 0 || u.queued[1].Text != literal {
		t.Fatal("draft bindings crossed a recovery boundary")
	}
}

func TestRecoveredDraftBindingChangeNeedsPaint(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	literal := u.editor.Text
	u.key(termui.Enter)
	u.editor.Set(literal)
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	u.cancel = nil
	u.handleKeys([]string{"\x03"})
	if u.editor.Text != literal || len(u.editor.Images) != 0 || !u.reviewingDraft {
		t.Fatal("expected the parked literal marker")
	}
	u.cancel = func() {}
	u.handleKeys([]string{termui.Up, termui.Enter})
	if len(u.queued) != 0 || len(u.editor.Images) != 1 || u.editor.Text != literal {
		t.Fatal("recalled screenshot bypassed confirmation")
	}
	u.handleKeys([]string{termui.Enter})
	if len(u.queued) != 1 || len(u.queued[0].Images) != 1 {
		t.Fatal("did not submit confirmed screenshot")
	}
}

func TestCutDraftSurvivesSettingsCommand(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	body := strings.Repeat("secret\n", 24)
	u.key(termui.Paste + body)
	literal := u.editor.Text
	u.key("\x15")
	u.key(termui.Paste + "/speed fast")
	u.key(termui.Enter)
	u.key("\x19")
	u.key(termui.Enter)
	if len(u.queued) != 1 || len(u.queued[0].Images) != 1 || !strings.Contains(u.queued[0].Text, body) {
		t.Fatal("lost cut screenshot or paste after a settings command")
	}
	u.key(termui.Paste + literal)
	u.key(termui.Enter)
	u.key(termui.Up)
	if u.editor.Text != literal || len(u.editor.Images)+len(u.editor.Pastes) != 0 {
		t.Fatal("changed literal markers or rebound them to the clipboard", u.editor.Text)
	}
}

func TestCompletedShellPersistsOnQuit(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.userShell("!printf 'shared-%s' 'result'")
	done := nextShellEvent(t, u)
	u.submit("unsent follow-up")
	u.quit()
	done.done()
	if input := obj.Compact(u.a.Items()); !strings.Contains(input, "shared-result") || strings.Contains(input, "unsent follow-up") || u.busy() {
		t.Fatal("shutdown did not save only the successful shell result")
	}
}

func TestBusyProviderNoticeWithPendingSpeed(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.submit("/speed fast")
	u.submit("/model openrouter:vendor/other")
	for width, pending := range map[int]string{38: "…", 50: "pending", 60: "pending", 80: "pending"} {
		u.screen.Width = width
		line := ansi.Strip(u.footer())
		if !strings.Contains(line, "between turns") || !strings.Contains(line, pending) || !strings.Contains(line, "⚡") || ansi.StringWidth(line) > width {
			t.Error("missing warning or pending setting", line)
		}
	}
}

func TestCutDraftReservesLiteralMarkers(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	literal := "example [Image #2] [Pasted text #2 +25 lines] "
	u.editor.Set(literal)
	u.addImage(shotA)
	u.key(termui.Paste + strings.Repeat("secret\n", 24))
	u.key("\x15")
	u.key(termui.Paste + "/speed fast")
	u.key(termui.Enter)
	u.key("\x19")
	if msg := u.compose(u.editor.Text); len(msg.Images) != 1 || !strings.Contains(msg.Text, "secret") {
		t.Fatal("missing deliberate attachments")
	}
	for range 4 { // both trailing markers and their spaces
		u.key("\x7f")
	}
	u.key(termui.Enter)
	if len(u.queued) != 1 || len(u.queued[0].Images) != 0 || u.queued[0].Text != literal {
		t.Fatal("literal markers captured deleted attachments")
	}
}

func TestBusyPickerStaysScopedAfterTurn(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.modelPicker()
	u.cancel = nil
	u.finishWork(nil, false)
	u.panel.Complete(0, "openrouter:vendor/model")
	if u.c.Base != config.OpenAI || !strings.Contains(u.flash, "between turns") {
		t.Fatal("delayed picker authorized a different endpoint", u.c.Base, u.flash)
	}
}

func TestYankReservesUndoMarkers(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	u.key(termui.Paste + strings.Repeat("private\n", 20))
	u.key("\x15")
	u.key(termui.Paste + "/speed standard")
	u.key(termui.Enter)
	literal := "example [Image #2][Pasted text #2 +21 lines]"
	u.key(termui.Paste + literal)
	u.key("\x7f")
	u.key("\x7f")
	u.key("\x19")
	if msg := u.compose(u.editor.Text); len(msg.Images) != 1 || !strings.Contains(msg.Text, "private") {
		t.Fatal("missing deliberate attachments")
	}
	for range 3 {
		u.key("\x1f")
	}
	if u.editor.Text != literal {
		t.Fatal("undo did not restore the literal markers", u.editor.Text)
	}
	u.key(termui.Enter)
	if len(u.queued) != 1 || len(u.queued[0].Images) != 0 || u.queued[0].Text != literal {
		t.Fatal("undo bound literal markers to cut attachments")
	}
}

func TestIdleLevelsWithBackgroundJob(t *testing.T) {
	u, request, reply := settingsApp(t)
	defer u.closeAgent()
	u.submit("run a job")
	request()
	reply(Item{"type": "function_call", "name": "bash", "call_id": "job", "arguments": `{"command":"sleep 30","background":true}`}, 100)
	request()
	reply(model.Assistant(config.Responses, "working"), 120)
	finishImageTurn(t, u)
	if lock, err := u.s.Lock(); err == nil {
		lock.Close()
		t.Fatal("expected the job to keep the session locked")
	}
	u.key(termui.Faster)
	u.key(termui.Lower)
	u.finishLevelSave()
	saved, err := u.s.Config()
	if err != nil || saved.Speed() != "fast" || saved.Effort != "medium" || u.a.Config.Speed() != "fast" || u.a.Config.Effort != "medium" {
		t.Fatal("background job blocked idle settings", err, saved.Speed(), saved.Effort)
	}
	if lock, err := u.s.Lock(); err == nil {
		lock.Close()
		t.Fatal("settings released the active job's lock")
	}
}

func TestSharedShellStaysOnLoginEndpoint(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			defer u.closeAgent()
			u.cancel = func() {}
			u.userShell("!printf 'only-%s' original")
			shell := nextShellEvent(t, u)
			if when == "before" {
				shell.done()
			}
			u.cancel = nil
			u.finishWork(func() queueAction { return u.walletChanged(services[2].save("test-key", false)) }, false)
			if when == "after" {
				shell.done()
			}
			saved, err := u.s.Config()
			if err != nil || saved.Provider != config.Responses || !strings.Contains(obj.Compact(u.a.Items()), "only-original") {
				t.Fatal("shell output crossed providers", err)
			}
		})
	}
}

func TestRecoveredDraftBehindWorkerNeedsPaint(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.submit("only if confirmed")
	u.view = &workerView{}
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	u.handleKeys([]string{"\x04", termui.Enter})
	if u.view != nil || len(u.queued) != 0 || !u.reviewingDraft || u.editor.Text != "only if confirmed" {
		t.Fatal("closing a subagent confirmed a hidden parent draft")
	}
	u.handleKeys([]string{termui.Enter})
	if len(u.queued) != 1 || u.queued[0].Text != "only if confirmed" {
		t.Fatal("visible parent draft could not be confirmed")
	}
}

func TestDeletedMarkersStayInsideUndo(t *testing.T) {
	for _, cut := range []bool{false, true} {
		t.Run(map[bool]string{true: "cut", false: "delete"}[cut], func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			u.addImage(shotA)
			u.key(termui.Paste + strings.Repeat("private\n", 20))
			literal := u.editor.Text
			u.key(termui.Enter)
			u.a.AcknowledgeSettings(true)
			u.settleQueue(restoreDraft)
			steps := 4
			if cut {
				u.key("\x15")
				steps = 1
			} else {
				for range steps {
					u.key("\x7f")
				}
			}
			u.key(termui.Paste + "Explain " + literal)
			for range steps + 1 {
				u.key("\x1f")
			}
			if m := u.compose(u.editor.Text); !strings.Contains(m.Text, "private") || len(m.Images) != 1 {
				t.Fatal("undo lost the original attachments")
			}
			for range steps + 1 {
				u.key("\x1b_")
			}
			u.key(termui.Enter)
			if len(u.queued) != 1 || u.queued[0].Text != "Explain "+literal || len(u.queued[0].Images) != 0 {
				t.Fatal("literal markers expanded deleted attachments")
			}
		})
	}
}

func TestResumedFallbackEffortFollowsModelSwitch(t *testing.T) {
	for _, flag := range []string{"", "low"} {
		t.Run("override="+flag, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			// Without model options a switch inherits the fitted effort rather
			// than reloading a configured default.
			delete(u.opts.settings, "model_options")
			u.open(session.Session{}, false, true)
			u.submit("/model " + config.PersistentModel + " persistent")
			if !u.c.Persistent() {
				t.Fatal("expected persistent startup model", u.c.Model, u.c.Effort)
			}
			u.opts.flags = Item{"model": "gpt-6.1-sol", "reasoning_effort": flag}
			u.open(u.s, false, true)
			u.submit("first")
			request()
			u.submit("/model " + config.PersistentModel)
			preview := u.c.Effort
			reply(Item{"type": "function_call", "name": "bash", "call_id": "c", "arguments": `{"command":"printf done"}`}, 100)
			next := request()
			reply(model.Assistant(config.Responses, "finished"), 180)
			finishImageTurn(t, u)
			want := "high"
			if flag != "" {
				want = "persistent"
			}
			u.open(u.s, false, false)
			if next.Get("reasoning").String("effort") != preview || u.c.Effort != want {
				t.Fatal("saved effort differs from accepted setting", preview, next.Get("reasoning"), u.c.Effort)
			}
		})
	}
}

func TestLoginPreservesSharedShellBeforeFirstPrompt(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	defer u.closeAgent()
	u.userShell("!printf 'only-%s' original")
	nextShellEvent(t, u).done()
	if u.busy() || !strings.Contains(obj.Compact(u.a.Items()), "only-original") {
		t.Fatal("expected persisted shell context")
	}
	u.walletChanged(services[2].save("test-key", false))
	if saved, err := u.s.Config(); err != nil || saved.Base != config.OpenAI || u.c.Base != config.OpenAI {
		t.Fatal("login migrated saved shell context", err, saved.Base)
	}
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	u.setModel("openrouter:vendor/model")
	if u.c.Provider != config.Chat || !strings.Contains(obj.Compact(u.a.Items()), "only-original") {
		t.Fatal("explicit provider change failed", u.c.Base)
	}
}

func TestRecoveredUndoNeedsPaint(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	u.addImage(shotA)
	literal := u.editor.Text
	u.key(termui.Enter)
	u.a.AcknowledgeSettings(true)
	u.settleQueue(restoreDraft)
	u.key("\x15")
	u.key(termui.Paste + literal)
	if len(u.editor.Images) != 0 {
		t.Fatal("expected literal marker")
	}
	u.handleKeys([]string{"\x1f", "\x1f", termui.Enter})
	if len(u.queued) != 0 || len(u.editor.Images) != 1 || u.editor.Text != literal {
		t.Fatal("undo restored an unseen screenshot and submitted it")
	}
	u.handleKeys([]string{termui.Enter})
	if len(u.queued) != 1 || len(u.queued[0].Images) != 1 {
		t.Fatal("confirmation lost the screenshot")
	}
}

func TestRecalledLiteralIsNotTheAttachedDraft(t *testing.T) {
	for _, kind := range []string{"image", "paste"} {
		t.Run(kind, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			if kind == "image" {
				u.addImage(shotA)
			} else {
				u.paste(strings.Repeat("private", 300))
			}
			literal := u.editor.Text
			u.key(termui.Enter)
			u.key("\x10")
			u.key("\x15")
			u.key(termui.Paste + literal)
			u.a.AcknowledgeSettings(true)
			u.settleQueue(restoreDraft)
			if u.editor.Text != literal || len(u.editor.Images)+len(u.editor.Pastes) != 1 || len(u.recovered) != 1 {
				t.Fatal("recovery discarded a distinct literal draft", u.editor.Text, len(u.recovered))
			}
			u.editor.Set("")
			u.nextRecovered()
			if m := u.compose(u.editor.Text); m.Text != literal || len(m.Images) != 0 {
				t.Fatal("recovered literal acquired private contents")
			}
		})
	}
}

func TestFirstQueuedPromptIncludesInstructionsInWindowCheck(t *testing.T) {
	u := windowApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height = 100, 30
	u.submit("/model " + config.PersistentModel)
	u.submit("/window extended")
	if err := os.WriteFile(config.Path("AGENTS.md"), []byte(strings.Repeat("i", 39000)), 0600); err != nil {
		t.Fatal(err)
	}
	u.userShell("!printf ready")
	done := nextShellEvent(t, u)
	u.submit("/window default")
	u.key(termui.Paste + strings.Repeat("a", 990000))
	draft := u.editor.Text
	u.key(termui.Enter)
	done.done()
	if u.busy() || u.c.Window != 500000 || u.editor.Text != draft || !strings.Contains(visibleLines(u.conversation()), "/compact") {
		u.interrupt()
		t.Fatal("queued first turn was released without counting instructions", u.c.Window, len(u.editor.Text))
	}
}

func TestLiteralMarkerDoesNotAcquireRecalledAttachments(t *testing.T) {
	for _, how := range []string{"paste", "yank", "typed", "after", "join"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			u.addImage(shotA)
			u.paste(strings.Repeat("private\n", 22))
			literal := "Explain " + u.editor.Text
			u.key(termui.Enter)
			u.key(termui.Up) // withdraw the queue entry, leaving its history entry
			u.key("\x15")
			if how == "yank" {
				u.key(termui.Paste + literal)
				u.key("\x15")
			}
			u.key(termui.Up)
			if how != "after" {
				u.key("\x01")
			}
			switch how {
			case "yank":
				u.key("\x19")
			case "join":
				u.key(termui.Paste + strings.Replace(literal, "Image", "Ixmage", 1))
				u.editor.At = strings.Index(u.editor.Text, "xmage")
				u.key("\x04")
				u.editor.At = len(literal)
			case "typed":
				for _, r := range literal {
					u.key(string(r))
				}
			default:
				u.key(termui.Paste + literal)
			}
			if m := u.compose(u.editor.Text); len(m.Images) != 1 || strings.Count(m.Text, "private") != 22 || !strings.Contains(m.Text, literal) {
				t.Fatal("literal changed or attachment lost", u.editor.Text)
			}
			if how == "after" {
				u.editor.At = len(u.editor.Text) - len(literal)
				u.key("\x15")
			} else {
				u.key("\x0b")
			}
			u.key("\x1f")
			u.key("\x1b_")
			u.key(termui.Enter)
			if len(u.queued) != 1 || u.queued[0].Text != literal || len(u.queued[0].Images) != 0 {
				t.Fatal("literal marker acquired deleted contents")
			}
		})
	}
}

func TestFailedForegroundShellShareDoesNotPromiseDelivery(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 120, 30
	lock, err := u.s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	u.userShell("!printf hello")
	nextShellEvent(t, u).done()
	if log := visibleLines(u.conversation()); strings.Contains(log, "will see this output") || len(u.a.Items()) != 0 {
		t.Fatal(log)
	}
}

func TestEditedPasteCannotRetainDeletedScreenshot(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	literal := "example [Image #2]" + strings.Repeat("\nline", 21)
	u.paste(literal)
	u.editor.Insert("\n")
	u.addImage(shotA)
	u.key("\x15")
	u.key("\x19")
	u.editDraft(func(name string) error {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		body, marker, ok := strings.Cut(string(data), "\n[Image #")
		if !ok || marker == "" || strings.TrimSpace(body) != literal {
			t.Fatal("incorrect external draft", string(data))
		}
		return os.WriteFile(name, []byte(body), 0600)
	})
	u.key(termui.Enter)
	if len(u.queued) != 1 || strings.TrimSpace(u.queued[0].Text) != literal || len(u.queued[0].Images) != 0 {
		t.Fatal("literal in edited paste retained the deleted screenshot")
	}
}

func TestPastedCommandArgumentKeepsWhitespace(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("commands", "check.md"), []byte("def f():\n$ARGUMENTS\n"), 0600); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("    pass\n", 21)
	u.editor.Insert("/check ")
	u.paste(body)
	u.key(termui.Enter)
	if len(u.queued) != 1 || u.queued[0].Text != "def f():\n"+body {
		t.Fatal("paste lost indentation or trailing newline", u.queued)
	}
}

func TestTemplateQuoteDeterminesLiveArguments(t *testing.T) {
	const markers = "[Image #1] [Pasted text #1 +22 lines]"
	body := strings.Repeat("    private\n", 21)
	for _, tc := range []struct {
		name, template, prefix, want string
		images                       int
	}{
		{"quoted", "> $ARGUMENTS", "", "> " + markers, 0},
		{"inline", "Review $ARGUMENTS", "> ", "Review > [Image #1] " + body, 1},
		{"literal", "Example " + markers + "\n> $ARGUMENTS", "", "Example " + markers + "\n> " + markers, 0},
		{"both", "> $ARGUMENTS\n\n$ARGUMENTS", "", "> " + markers + "\n\n[Image #1] " + body, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := sessionApp(t, config.OpenAI)
			u.cancel = func() {}
			if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config.Path("commands", "check.md"), []byte(tc.template), 0600); err != nil {
				t.Fatal(err)
			}
			u.editor.Insert("/check " + tc.prefix)
			u.addImage(shotA)
			u.paste(body)
			u.key(termui.Enter)
			if len(u.queued) != 1 {
				t.Fatal("expected one prompt")
			}
			if got := u.queued[0]; got.Text != tc.want || len(got.Images) != tc.images {
				t.Fatalf("got %q with %d images; want %q with %d", got.Text, len(got.Images), tc.want, tc.images)
			}
		})
	}
}

func TestCommandRecoveryPreservesTypedBindings(t *testing.T) {
	for _, tc := range []struct {
		name, template string
		images         int
	}{{"quoted", "> $ARGUMENTS", 0}, {"inline", "Review $ARGUMENTS", 1}} {
		for _, action := range []string{"withdraw", "reject"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				u := sessionApp(t, config.OpenAI)
				u.cancel = func() {}
				if err := os.MkdirAll(config.Path("commands"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(config.Path("commands", "check.md"), []byte(tc.template), 0600); err != nil {
					t.Fatal(err)
				}
				u.editor.Insert("/check ")
				if tc.name == "inline" {
					u.editor.Insert("\n")
				}
				u.addImage(shotA)
				u.paste(strings.Repeat("private\n", 25))
				if tc.name == "inline" {
					u.editor.At = len("/check \n")
					u.editor.Insert("> ")
				}
				raw := u.editor.Text
				u.key(termui.Enter)
				before := u.queued[0].Message
				if len(before.Images) != tc.images || strings.Contains(before.Text, "private") != (tc.images > 0) {
					t.Fatal("wrong original expansion", before.Text)
				}
				if action == "withdraw" {
					u.key(termui.Up)
				} else {
					u.a.AcknowledgeSettings(true)
					u.settleQueue(restoreDraft)
				}
				if u.editor.Text != raw || len(u.editor.Images) != 1 || len(u.editor.Pastes) != 1 {
					t.Fatal("lost the original draft or bindings", u.editor.Text)
				}
				u.key(termui.Enter)
				if after := u.queued[0].Message; after.Text != before.Text || len(after.Images) != tc.images {
					t.Fatal("resubmission changed the prompt", after.Text)
				}
			})
		}
	}
}

func TestOnlyAttachmentsOverLimitRequireReattachment(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.cancel = func() {}
	for range maxAttachments + 1 {
		u.addImage(shotA)
	}
	u.key(termui.Enter)
	u.key(termui.Up)
	if !strings.HasSuffix(u.editor.Text, "[reattach image] ") || len(u.editor.Images) != maxAttachments {
		t.Fatal("expected only the excess attachment to be marked", u.editor.Text)
	}
}
