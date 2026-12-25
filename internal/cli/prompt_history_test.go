package cli

import (
	"os"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestPromptHistoryStaysInSession(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	for _, msg := range []Item{
		{"text": "first"},
		{"text": "queued", "queued": true},
		{"text": "shared shell output", "context_only": true},
	} {
		if err := u.s.Append("user", msg); err != nil {
			t.Fatal(err)
		}
	}
	// Even a newer session in the very same project must not supply prompts.
	other, err := session.Create(u.c, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Append("user", Item{"text": "unrelated"}); err != nil {
		t.Fatal(err)
	}
	saved, err := session.Open(u.s.Path)
	if err != nil {
		t.Fatal(err)
	}
	u.open(saved, false, false)
	// Navigation and search should still work without reopening the log.
	path := saved.File(session.HistoryFile)
	if err := os.Rename(path, path+".unavailable"); err != nil {
		t.Fatal(err)
	}
	u.editor.Set("draft")
	for _, step := range []struct{ key, want string }{
		{termui.Up, "queued"}, {termui.Up, "first"}, {termui.Up, "first"},
		{termui.Down, "queued"}, {termui.Down, "draft"},
	} {
		u.key(step.key)
		if u.editor.Text != step.want {
			t.Fatalf("after %q got %q, want %q", step.key, u.editor.Text, step.want)
		}
	}
	u.key("\x12") // Ctrl+R
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "queued" || u.panel.Choices[1].Label != "first" {
		t.Fatalf("unexpected history picker: %+v", u.panel)
	}
	u.key(termui.Esc)
	if err := os.Rename(path+".unavailable", path); err != nil {
		t.Fatal(err)
	}
	u.slash("/new", "")
	u.key(termui.Up)
	if u.s.ID == saved.ID || u.editor.Text != "" {
		t.Fatal("new session inherited prompt history")
	}
}

func TestPromptHistoryAfterRewind(t *testing.T) {
	u := rewindApp(t)
	saveTurn(t, u.s, "second")
	u.reloadHistory()
	u.key(termui.Up)
	u.key(termui.Down)
	u.rewind()
	u.key(termui.Enter) // before second
	u.key(termui.Enter) // conversation only
	u.key(termui.Up)
	if u.editor.Text != "first" {
		t.Fatalf("expected the last retained prompt, got %q", u.editor.Text)
	}
	u.key(termui.Down)
	if u.editor.Text != "second" {
		t.Fatalf("lost the draft restored by rewind: %q", u.editor.Text)
	}
}

func TestRecallPastedCommandAfterReopen(t *testing.T) {
	for _, tc := range []struct{ how, prefix string }{
		{"up", "/help sample"}, {"search", "!printf sample"}, {"rewind", "!!printf sample"},
	} {
		t.Run(tc.how, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			literal := tc.prefix + strings.Repeat("\n# comment", 20)
			u.key(termui.Paste + literal)
			u.key(termui.Enter)
			request()
			reply(model.Assistant(config.Responses, "done"), 100)
			finishImageTurn(t, u)
			u.open(u.s, false, false)
			switch tc.how {
			case "up":
				u.key(termui.Up)
				u.key(termui.Down)
				u.key(termui.Up)
			case "search":
				u.key("\x12")
				u.key(termui.Enter)
			case "rewind":
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			}
			if strings.HasPrefix(u.editor.Text, tc.prefix) {
				t.Fatal("restored literal text as a command", u.editor.Text)
			}
			u.cancel = func() {} // inspect the message queued by Enter
			u.key(termui.Enter)
			if len(u.queued) != 1 || strings.TrimSpace(u.queued[0].Text) != literal {
				t.Fatal("recalled paste was not sent as literal text")
			}
		})
	}
}

func TestRecallLocalCommandKeepsTypedForm(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.rememberDraft("/check sample", nil)
	u.key(termui.Up)
	if u.editor.Text != "/check sample" {
		t.Fatal("escaped a locally typed command", u.editor.Text)
	}
}

func TestRecallImageAfterReopen(t *testing.T) {
	for _, how := range []string{"up", "search", "rewind", "missing"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			if err := os.Mkdir(u.s.File(".checkpoints"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := files.WriteJSON(u.s.File(".checkpoints/old"), Item{"provider": u.c.Provider, "items": []Item{}}); err != nil {
				t.Fatal(err)
			}
			saved := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(shotA)}})
			if err := u.s.Append("user", Item{"text": "old [Image #1]", "checkpoint": "old", "attachments": saved}); err != nil {
				t.Fatal(err)
			}
			if how == "missing" {
				if err := os.RemoveAll(u.s.File("image-blobs")); err != nil {
					t.Fatal(err)
				}
			}
			u.open(u.s, false, false)
			u.addImage(shotB)
			draft := u.editor.Text
			switch how {
			case "search":
				u.key("\x12")
				u.key(termui.Enter)
			case "rewind":
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			default:
				u.key(termui.Up)
			}
			if !strings.HasPrefix(u.editor.Text, "old ") {
				t.Fatal(u.editor.Text)
			}
			images := u.compose(u.editor.Text).Images
			if how == "missing" {
				if len(images) != 0 || !strings.Contains(u.editor.Text, "reattach") {
					t.Fatalf("missing blob rebound to a draft: %v", images)
				}
			} else if len(images) != 1 || images[0].String("image_url") != model.DataURL(shotA) {
				t.Fatalf("recalled wrong attachment: %v", images)
			}
			if how == "up" {
				u.key(termui.Down)
				if u.editor.Text != draft || u.compose(draft).Images[0].String("image_url") != model.DataURL(shotB) {
					t.Fatal("overwrote the current draft")
				}
			}
		})
	}
}

func TestRepeatedRecallDoesNotDuplicateImages(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	if err := u.s.Append("user", Item{"text": "old [Image #1] [Image #1]", "attachments": []Item{{"type": "input_image", "image_url": model.DataURL(shotA)}}}); err != nil {
		t.Fatal(err)
	}
	u.open(u.s, false, false)
	u.addImage(shotB)
	for range 4 {
		u.key(termui.Up)
		u.key(termui.Down)
	}
	if len(u.editor.Images) != 1 || len(u.historyBindings[0].images) != 1 || u.editor.LastImage != 2 {
		t.Fatalf("allocated %d image entries for two images", u.editor.LastImage)
	}
}

func TestSavedScreenshotIgnoresPastedMarker(t *testing.T) {
	for _, how := range []string{"reopen", "rewind"} {
		t.Run(how, func(t *testing.T) {
			u, request, reply := settingsApp(t)
			literal := "/help sample 📷 [Image #2]" + strings.Repeat("\nline", 21)
			u.paste(literal)
			u.editor.Insert("\nA: ")
			u.addImage(shotA)
			u.editor.Insert("\nB: ")
			u.addImage(shotB)
			u.key(termui.Enter)
			input := request().Objects("input")
			parts := input[len(input)-1].Objects("content")
			if len(parts) != 3 || len(parts[1]) != 3 || len(parts[2]) != 3 || !strings.Contains(parts[0].String("text"), literal) {
				t.Fatal("unexpected provider payload")
			}
			reply(model.Assistant(config.Responses, "done"), 100)
			finishImageTurn(t, u)
			if how == "rewind" {
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			} else {
				u.open(u.s, false, false)
				u.key(termui.Up)
			}
			u.editor.At = strings.LastIndex(u.editor.Text, "\nB: ") + 1
			u.key("\x15")
			if got := u.compose(u.editor.Text); len(got.Images) != 1 || got.Images[0].String("image_url") != model.DataURL(shotB) {
				t.Error("removed screenshot A but did not keep B", u.editor.Text)
			}
			u.key("\x1f")
			u.editor.At = strings.Index(u.editor.Text, "\nA: ")
			if u.editor.At < 0 {
				t.Fatal("missing recalled caption", u.editor.Text)
			}
			u.key("\x0b")
			if got := u.compose(u.editor.Text); len(got.Images) != 0 || strings.TrimSpace(got.Text) != literal {
				t.Error("pasted example acquired an attachment", got.Text)
			}
		})
	}
}

func TestRepeatedRecallKeepsSavedLiteralMarker(t *testing.T) {
	u, request, reply := settingsApp(t)
	literal := "pasted example [Image #1]" + strings.Repeat("\nline", 21)
	u.paste(literal)
	u.key(termui.Enter)
	request()
	reply(model.Assistant(config.Responses, "done"), 100)
	finishImageTurn(t, u)
	u.open(u.s, false, false)
	u.addImage(shotA)
	for range 2 {
		u.key(termui.Up)
		if m := u.compose(u.editor.Text); strings.TrimSpace(m.Text) != literal || len(m.Images) != 0 {
			t.Fatalf("recalling an example changed it: %q", m.Text)
		}
		u.key(termui.Down)
	}
}

func TestRecallCombinedFollowUpsWithLiteralMarker(t *testing.T) {
	u, request, reply := settingsApp(t)
	u.userShell("!!printf done")
	done := nextShellEvent(t, u)
	u.submit("one")
	u.submit("example [Image #1]")
	done.done()
	request()
	reply(model.Assistant(config.Responses, "ok"), 100)
	finishImageTurn(t, u)
	u.open(u.s, false, false)
	u.key(termui.Up)
	if u.editor.Text != "one\n\nexample [Image #1]" {
		t.Fatal("combined prompt lost its literal marker", u.editor.Text)
	}
}
