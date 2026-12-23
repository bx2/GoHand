package cli

import (
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/termui"
)

func TestRecoveredDraftWaitsForLevelRollbackPaint(t *testing.T) {
	for _, when := range []string{"same read", "next read"} {
		t.Run(when, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.submit("/speed fast")
			if u.afterLevelPaint() || u.c.Speed() != "fast" {
				t.Fatal("expected Fast")
			}
			u.cancel = func() {}
			u.submit("follow-up")
			u.a.AcknowledgeSettings(true)
			u.cancel = nil
			u.settleQueue(restoreDraft)

			// Another terminal changed the model, so saving Standard will fail.
			other := u.c
			other.Model = config.PersistentModel
			if err := u.s.SaveConfig(other); err != nil {
				t.Fatal(err)
			}
			if when == "same read" {
				u.handleKeys([]string{termui.Slower, termui.Enter, termui.Enter})
			} else {
				u.handleKeys([]string{termui.Slower})
				if u.c.Speed() != "standard" || !u.afterLevelPaint() {
					t.Fatal("expected Standard preview followed by a failed save")
				}
				u.handleKeys([]string{termui.Enter, termui.Enter})
			}
			if u.busy() || !u.reviewingDraft || u.editor.Text != "follow-up" || u.c.Speed() != "fast" {
				t.Fatal("confirmed before the Fast rollback was visible", u.busy(), u.editor.Text, u.c.Speed())
			}
			u.afterLevelPaint()
			u.handleKeys([]string{termui.Enter})
			if !u.busy() || request()["service_tier"] != "fast" {
				t.Fatal("fresh Enter did not confirm the displayed Fast tier")
			}
			reply(model.Assistant(config.Responses, "done"), 100)
			finishImageTurn(t, u)
		})
	}
}

func TestTemporaryModelRollbackWaitsForPaint(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.opts.flags = Item{"model": "gpt-5.4-mini", "speed": "fast"}
	u.open(u.s, false, true)
	u.submit("first")
	if req := request(); req["service_tier"] != "fast" || !u.a.TemporaryModel() {
		t.Fatal("expected temporary Fast model")
	}
	u.submit("/speed standard")
	u.submit("only if standard")
	reply(model.Assistant(config.Responses, "finished"), 260000)
	finishImageTurn(t, u)
	if u.busy() || !u.reviewingDraft || u.c.Speed() != "fast" || u.editor.Text != "only if standard" {
		t.Fatal("expected a rejected promotion and a restored draft")
	}
	u.afterLevelPaint()
	u.handleKeys([]string{termui.Slower, termui.Enter, termui.Enter})
	if u.busy() || !u.reviewingDraft || u.c.Speed() != "fast" || u.editor.Text != "only if standard" {
		t.Fatal("failed synchronous downgrade released the draft before showing Fast")
	}
}

func TestRollbackBehindShortcutsAndCompletions(t *testing.T) {
	for _, overlay := range []string{"shortcuts", "completion"} {
		t.Run(overlay, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.screen.Width, u.screen.Height = 80, 16
			u.opts.flags = Item{"model": "gpt-5.4-mini", "speed": "fast"}
			u.open(u.s, false, true)
			u.submit("first")
			request()
			u.submit("/speed standard")
			if overlay == "shortcuts" {
				u.submit("follow-up")
				u.key("?")
			} else {
				u.key(termui.Paste + "/init")
				if len(u.menu) == 0 {
					t.Fatal("expected suggestions")
				}
			}
			reply(model.Assistant(config.Responses, "finished"), 260000)
			finishImageTurn(t, u)
			if !u.levelRollback || u.c.Speed() != "fast" {
				t.Fatal("expected failed downgrade")
			}
			rows, _, _ := u.frame()
			u.afterLevelPaint()
			if overlay == "shortcuts" {
				u.handleKeys([]string{termui.Enter, termui.Enter})
				if u.busy() || u.shortcuts || u.editor.Text != "follow-up" {
					t.Fatal("closing shortcuts sent the hidden draft")
				}
				rows, _, _ = u.frame()
				u.afterLevelPaint()
			}
			if !strings.Contains(visibleLines(rows[len(rows)-1:]), "⚡") || u.levelRollback {
				t.Fatal("Fast must be visible before confirmation", visibleLines(rows))
			}
			u.handleKeys([]string{termui.Enter})
			if !u.busy() || request()["service_tier"] != "fast" {
				t.Fatal("fresh Enter did not confirm visible Fast tier")
			}
			reply(model.Assistant(config.Responses, "done"), 260010)
			finishImageTurn(t, u)
		})
	}
}

func TestModelPickerCannotInheritRejectedTier(t *testing.T) {
	for _, when := range []string{"before notification", "after notification"} {
		t.Run(when, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			u.opts.flags = Item{"model": "gpt-5.4-mini", "speed": "fast"}
			u.open(u.s, false, true)
			u.submit("first")
			request()
			u.submit("/speed standard")
			u.modelPicker()
			u.key(termui.Paste + "gpt-6.2-sol")
			tool := func(id string) Item {
				return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
			}
			reply(tool("a"), 260000)
			if req := request(); req["service_tier"] != "fast" {
				t.Fatal("expected the temporary model promotion to fail")
			}
			if when == "after notification" {
				for u.pendingSettings != nil {
					ev := nextShellEvent(t, u)
					u.observe(ev.kind, ev.data)
				}
				u.afterLevelPaint() // picker hides the restored tier
			}
			u.handleKeys([]string{termui.Enter})
			reply(tool("b"), 260100)
			next := request()
			reply(model.Assistant(config.Responses, "finished"), 260200)
			finishImageTurn(t, u)
			if next["model"] != "gpt-5.4-mini" || u.c.Model != "gpt-5.4-mini" || u.panel != nil || !u.levelRollback {
				t.Fatal("stale picker switched at an unseen price", next["model"], next["service_tier"], u.footer())
			}
		})
	}
}

func TestRefusedProviderChangeWaitsForPaint(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("first")
	request()
	const followUp = "only for the new provider"
	u.editor.Set("/model openrouter:anthropic/claude-opus-5.5")
	u.handleKeys([]string{termui.Enter, termui.Paste + followUp, termui.Enter})
	reply(Item{"type": "function_call", "name": "bash", "call_id": "a", "arguments": `{"command":"printf done"}`}, 100)
	next := request()
	reply(model.Assistant(config.Responses, "finished"), 200)
	finishImageTurn(t, u)
	if u.editor.Text != followUp || strings.Contains(obj.Compact(next["input"]), followUp) || !u.levelRollback || !strings.Contains(visibleLines(u.conversation()), "between turns") {
		t.Fatal("follow-up sent before the refusal was visible", u.editor.Text)
	}
	u.afterLevelPaint()
	u.handleKeys([]string{termui.Enter})
	if !u.busy() {
		t.Fatal("fresh Enter should confirm the current provider")
	}
	request()
	reply(model.Assistant(config.Responses, "ok"), 300)
	finishImageTurn(t, u)
}

func TestUnseenDowngradeSurvivesEffortShortcut(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.submit("/speed fast")
	u.finishLevelSave()
	other := u.c
	if err := other.SetModel("gpt-6.2-sol"); err != nil {
		t.Fatal(err)
	}
	if err := u.s.SaveConfig(other); err != nil {
		t.Fatal(err)
	}
	u.submit("first")
	request()
	u.submit("/speed standard")
	tool := func(id string) Item {
		return Item{"type": "function_call", "name": "bash", "call_id": id, "arguments": `{"command":"printf done"}`}
	}
	reply(tool("a"), 100)
	if req := request(); req["service_tier"] != "fast" || u.c.Speed() != "standard" {
		t.Fatal("expected rejected Standard before notification", req["service_tier"], u.c.Speed())
	}
	// The shortcut can reveal the restored price, but not paint it yet.
	cmd := "/model " + config.PersistentModel
	u.editor.Set(cmd)
	u.handleKeys([]string{termui.Lower, termui.Enter})
	reply(tool("b"), 200)
	next := request()
	reply(model.Assistant(config.Responses, "finished"), 300)
	finishImageTurn(t, u)
	if next["model"] != config.DefaultModel || u.c.Model != config.DefaultModel || u.editor.Text != cmd || !u.levelRollback {
		t.Fatal("switched models at an unseen price", next["model"], next["service_tier"], u.editor.Text)
	}
	u.afterLevelPaint()
	u.handleKeys([]string{termui.Enter})
	if u.c.Model != config.PersistentModel || u.c.Speed() != "fast" {
		t.Fatal("fresh Enter did not select the model after showing the tier", u.c.Model, u.c.Speed())
	}
}

func TestBusyPickerKeepsLiteralCatalogID(t *testing.T) {
	const id = "custom:llama"
	u, request, reply := settingsApp(t)
	u.submit("/model custom:" + id)
	u.submit("first")
	if r := request(); r["model"] != id {
		t.Fatal("wrong initial model", r["model"])
	}
	u.modelPicker()
	u.key(termui.Enter)
	reply(model.Assistant(config.Responses, "done"), 100)
	finishImageTurn(t, u)
	if saved, err := u.s.Config(); err != nil || u.c.Model != id || saved.Model != id {
		t.Fatal("catalog ID was parsed as a wallet", u.c.Model, saved.Model, err)
	}
}
