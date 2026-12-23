package cli

import (
	"testing"

	"gohand/internal/config"
	"gohand/internal/model"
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
