package cli

import (
	"os"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestSlashCommandRecallWithoutEcho(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width = 82
	u.resetMenu()
	u.submit("/usage")
	if got := visibleLines(u.conversation()); strings.Contains(got, "/usage") || !strings.Contains(got, "model calls") {
		t.Fatal(got)
	}
	u.submit("/reminders")
	for _, want := range []string{"/reminders", "/usage"} {
		u.key(termui.Up)
		if u.editor.Text != want {
			t.Fatalf("recalled %q, want %q", u.editor.Text, want)
		}
	}
}

func TestRestoredPasteStaysLiteral(t *testing.T) {
	for _, how := range []string{"reopen", "rewind"} {
		t.Run(how, func(t *testing.T) {
			u, requests := uploadSession(t)
			body := "!printf literal" + strings.Repeat("\n", 20)
			u.key(termui.Paste + body)
			u.key(termui.Enter)
			finishImageTurn(t, u)
			if len(requests) != 1 {
				t.Fatal("original paste did not reach the model")
			}
			<-requests
			if how == "reopen" {
				u.open(u.s, false, false)
				u.key(termui.Up)
			} else {
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			}
			u.key(termui.Enter)
			finishImageTurn(t, u)
			for _, e := range u.log {
				if e["type"] == "shell" {
					t.Fatalf("restored paste ran as a command: %q", e.String("output"))
				}
			}
			if len(requests) != 1 {
				t.Fatal("restored paste did not reach the model")
			}
			items := (<-requests).Objects("input")
			if got := model.Text(items[len(items)-1]["content"]); !strings.Contains(got, body) {
				t.Fatalf("lost pasted text: %q", got)
			}
		})
	}
}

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
			if err := u.s.Append("user", Item{"text": "/usage [Image #1]", "checkpoint": "old", "attachments": saved}); err != nil {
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
			if !strings.HasPrefix(u.editor.Text, " /usage ") {
				t.Fatal(u.editor.Text)
			}
			images := u.compose(u.editor.Text).Images
			if how == "missing" {
				if len(images) != 0 || !strings.Contains(u.editor.Text, "reattach") {
					t.Fatalf("missing blob rebound to a draft: %v", images)
				}
			} else if len(images) != 1 || images[0].String("image_url") != saved[0].String("image_url") {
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
	if len(u.images) != 2 {
		t.Fatalf("allocated %d image entries for two images", len(u.images))
	}
}

func TestRecallMissingBoundSnapshot(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	parts := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(shotA)}})
	key := u.bindImage(parts[0].String("image_url"))
	u.history = []string{key + " " + key}
	u.historyImages[0] = parts
	u.historyAt = 1
	u.key(termui.Up)
	if got := u.editor.Text; got != u.history[0] {
		t.Fatal(got)
	}
	u.key(termui.Down)
	if err := os.RemoveAll(u.s.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	if got := u.restorePrompt(key, parts); got != "[reattach image]" {
		t.Fatal(got)
	}
	u.key(termui.Up)
	if u.editor.Text != "[reattach image] [reattach image]" || u.history[0] != key+" "+key {
		t.Fatal("stale marker or lost retry", u.editor.Text)
	}
}

func TestRecallIdenticalSnapshots(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	part := Item{"type": "input_image", "image_url": model.DataURL(shotA)}
	parts := model.SnapshotParts(u.s.Path, []Item{part, part})
	if err := u.s.Append("user", Item{"text": "[Image #1] [Image #2]", "attachments": parts}); err != nil {
		t.Fatal(err)
	}
	u.open(u.s, false, false)
	u.addImage(shotB) // restoring #1 may allocate #2
	u.key(termui.Up)
	got := u.compose(u.editor.Text).Images
	if len(got) != 2 || got[0]["image_url"] != parts[0]["image_url"] || got[1]["image_url"] != parts[1]["image_url"] {
		t.Fatal("collapsed distinct attachments", u.editor.Text)
	}
}

func TestSnapshotRemovedBeforeSend(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	defer u.interrupt()
	parts := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(shotA)}})
	u.history = []string{"> [Image #1]\nreview [Image #1]"}
	u.historyImages[0] = parts
	u.historyAt = 1
	u.key(termui.Up)
	if err := os.RemoveAll(u.s.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if u.busy() || len(u.history) != 1 || u.editor.Text != "> [Image #1]\nreview [reattach image]" {
		t.Fatal("should preserve the draft instead of sending without the image", u.editor.Text)
	}
}

func TestSnapshotRemovedInCollapsedPaste(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	defer u.interrupt()
	parts := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(shotA)}})
	u.history = []string{"[Image #1]"}
	u.historyImages[0] = parts
	u.historyAt = 1
	u.key(termui.Up)
	body := "!literal\n" + u.editor.Text + strings.Repeat("\nline", 20)
	u.key(termui.Down)
	u.key(termui.Paste + body)
	draft := u.editor.Text
	if !strings.HasPrefix(draft, "[Pasted text #") || !strings.HasPrefix(u.expandPastes(draft), body) {
		t.Fatal("expected collapsed text")
	}
	if err := os.RemoveAll(u.s.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	u.key(termui.Enter)
	if u.busy() || len(u.history) != 1 || u.editor.Text != draft || !strings.HasPrefix(u.expandPastes(draft), body) {
		t.Fatal("missing image was submitted or collapsed paste was lost", u.editor.Text)
	}
}
