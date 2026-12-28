package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

// Hold completions until the desired key/worker ordering, without relying
// on how fast the machine can resize an image.
func nextUploadEvent(t *testing.T, u *app) event {
	t.Helper()
	select {
	case ev := <-u.events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("waiting for upload event")
		return event{}
	}
}

func resized(t *testing.T, data []byte) []byte {
	t.Helper()
	out, err := model.Prepare(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func uploadSession(t *testing.T) (*app, <-chan Item) {
	t.Helper()
	requests := make(chan Item, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests <- req
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{model.Assistant(config.Responses, "ok")}})
	}))
	t.Cleanup(srv.Close)
	u := sessionApp(t, srv.URL)
	t.Cleanup(u.interrupt)
	return u, requests
}

func TestUploadCapturesFilesInOrder(t *testing.T) {
	wide, tall := previewPNG(t, 2304, 50), previewPNG(t, 50, 2304)
	for _, start := range []string{"idle", "worker finishing"} {
		t.Run(start, func(t *testing.T) {
			u, requests := uploadSession(t)
			var finish func()
			if start != "idle" {
				u.work("Busy", func(context.Context) completion { return func() queueAction { return sendQueued } })
				finish = nextUploadEvent(t, u).done
			}
			path := filepath.Join(u.c.Dir, "shot.png")
			if err := os.WriteFile(path, wide, 0600); err != nil {
				t.Fatal(err)
			}
			u.key(termui.Paste + "shot.png")
			if u.editor.Text != "[Image #1] " || len(u.uploads) != 1 {
				t.Fatal("paste didn't immediately reserve its marker")
			}
			if err := os.WriteFile(path, tall, 0600); err != nil {
				t.Fatal(err)
			}
			u.editor.Insert("compare with shot.png")
			caption := u.editor.Text
			u.key(termui.Enter)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if start == "idle" {
				u.queueShell(agent.ShellOutput{Command: "echo output", Output: "shared-output"})
			}
			u.submit("next")
			u.key("x")
			if !u.busy() || len(u.queued) != 2 || len(u.a.TakePending()) != 0 || len(u.uploads) != 2 {
				t.Fatal("sent before both captured images were prepared")
			}
			if finish != nil {
				finish()
			}
			finishImageTurn(t, u)
			if u.editor.Text != "x" || len(requests) != 1 || !slices.Equal(u.s.Prompts(), []string{caption, "next"}) {
				t.Fatal("unexpected draft, requests or prompts", u.editor.Text, len(requests), u.s.Prompts())
			}
			items := (<-requests).Objects("input")
			first := items[len(items)-2]
			if start == "idle" {
				if !strings.Contains(model.Text(first["content"]), "shared-output") {
					t.Fatal("shell output did not stay between the two prompts")
				}
				first = items[len(items)-3]
			}
			text := first.Objects("content")[0].String("text")
			if !strings.HasSuffix(text, caption) {
				t.Fatal("wrong caption", text)
			}
			checkImages(t, first, text, resized(t, wide), resized(t, tall))
			checkImages(t, items[len(items)-1], "next")
		})
	}
}

func TestUploadRetraction(t *testing.T) {
	wide := previewPNG(t, 2304, 30)
	want := model.DataURL(resized(t, wide))
	for _, how := range []string{"up", "escape", "escape after resize"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.addImage(wide)
			draft := u.editor.Text
			u.key(termui.Enter)
			ready := nextUploadEvent(t, u)
			switch how {
			case "up":
				u.queueShell(agent.ShellOutput{Command: "echo sent", Output: "shared-output"})
				u.key(termui.Up)
				finishImageTurn(t, u) // taking it back doesn't wait for pixels
				if !strings.Contains(files.Text(u.s.File(session.TranscriptFile)), "shared-output") {
					t.Fatal("retracted a shared shell result with its preceding draft")
				}
				ready.done()
			case "escape":
				u.submit("later")
				u.editor.Set("editing")
				u.key(termui.Esc)
				ready.done()
				draft += "\n\nlater\n\nediting"
			case "escape after resize":
				ready.done()
				finish := nextUploadEvent(t, u)
				u.key(termui.Esc)
				finish.done()
			}
			finishImageTurn(t, u)
			if u.editor.Text != draft || u.images["[Image #1]"] != want || len(u.s.Prompts()) != 0 {
				t.Fatal("lost or sent the draft", u.editor.Text)
			}
			if _, err := os.Stat(u.s.File("image-blobs")); !os.IsNotExist(err) {
				t.Fatal("persisted an unsent image")
			}
		})
	}
}

func TestPendingImageRecall(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.addImage(previewPNG(t, 2304, 30))
	draft := u.editor.Text
	u.key(termui.Enter)
	u.submit(draft + "[Image #2]") // literal marker
	u.addImage(shotB)
	u.recall(1)
	if imageMarker.MatchString(u.editor.Text) {
		t.Fatal("ambiguous recall bound another draft", u.editor.Text)
	}
	u.recall(0)
	if u.editor.Text != draft || !preparingImages(u.compose(draft).Images) {
		t.Fatal("lost live binding on recall")
	}
	u.key(termui.Esc)
	finishImageTurn(t, u)
}

func TestFailedImagePaste(t *testing.T) {
	broken := previewPNG(t, 2304, 30)[:33] // intact header but no pixel data
	for _, when := range []string{"before Enter", "after Enter"} {
		t.Run(when, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.history, u.historyAt = []string{"previous"}, 1
			u.addImage(broken)
			ready := nextUploadEvent(t, u)
			if when == "before Enter" {
				ready.done()
			}
			u.key(termui.Enter)
			if when == "after Enter" {
				ready.done()
			}
			finishImageTurn(t, u)
			if u.flash == "" || len(u.s.Prompts()) != 0 {
				t.Fatal("failed paste sent a marker-only prompt or lost its error")
			}
			u.key(termui.Up)
			if u.editor.Text != "previous" {
				t.Fatal("failed paste entered history", u.history)
			}
		})
	}
}

func TestFailedPastePreservesOtherImages(t *testing.T) {
	broken := previewPNG(t, 2304, 30)[:33]
	for _, when := range []string{"before Enter", "after Enter"} {
		t.Run(when, func(t *testing.T) {
			u, _ := uploadSession(t)
			u.addImage(broken)
			u.addImage(shotB)
			u.editor.Insert("caption\n> [Image #1]")
			if when == "before Enter" {
				nextUploadEvent(t, u).done()
			}
			u.key(termui.Enter)
			finishImageTurn(t, u)
			if len(u.history) != 1 || strings.TrimSpace(u.history[0]) != "[Image #2] caption\n> [Image #1]" || !slices.Equal(u.history, u.s.Prompts()) {
				t.Fatal("failed marker or quote lost its binding", u.history, u.s.Prompts())
			}
			u.open(u.s, false, false)
			u.key(termui.Up)
			images := u.compose(u.editor.Text).Images
			if len(images) != 1 {
				t.Fatal("lost the good image on reopen", u.editor.Text)
			}
			data, _, err := model.Attachment(u.s.Path, images[0].String("image_url"))
			if err != nil || !bytes.Equal(data, shotB) {
				t.Fatal("recalled the wrong image", err)
			}
		})
	}
}

func TestLaterPasteDoesNotChangeQueuedLiteral(t *testing.T) {
	u, _ := uploadSession(t)
	wide := previewPNG(t, 2304, 30)
	if err := os.WriteFile(filepath.Join(u.c.Dir, "shot.png"), wide, 0600); err != nil {
		t.Fatal(err)
	}
	u.submit("see shot.png")
	u.submit("[Image #1]")
	u.addImage(wide)
	finishImageTurn(t, u)
	if !slices.Equal(u.s.Prompts(), []string{"see shot.png", "[Image #1]"}) {
		t.Fatal("changed earlier literal text", u.s.Prompts())
	}
}

func TestUploadSparePath(t *testing.T) {
	wide, tall := previewPNG(t, 2304, 30), previewPNG(t, 30, 2304)
	for _, mode := range []string{"needed", "unused"} {
		t.Run(mode, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
			defer u.interrupt()
			write := func(name string, data []byte) {
				if err := os.WriteFile(filepath.Join(u.c.Dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range strings.Fields("a.png b.png c.png d.png e.png f.png g.png") {
				write(name, shotA)
			}
			last, want := wide, wide
			if mode == "needed" {
				last, want = wide[:33], tall
			}
			write("h.png", last)
			write("i.png", tall)
			u.submit("a.png b.png c.png d.png e.png f.png g.png h.png i.png")
			write("i.png", shotB)
			nextUploadEvent(t, u).done()
			if mode == "needed" {
				nextUploadEvent(t, u).done()
			}
			parts := u.queued[0].Images
			if len(u.uploads) != 0 || u.staged() || len(parts) != maxAttachments || parts[7].String("image_url") != model.DataURL(resized(t, want)) {
				t.Fatal("didn't select first eight good images")
			}
			u.key(termui.Esc)
			finishImageTurn(t, u)
		})
	}
}

func TestRetractPathUploads(t *testing.T) {
	wide := previewPNG(t, 2304, 30)
	for _, key := range []string{termui.Up, termui.Esc} {
		t.Run(key, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			for _, name := range []string{"broken.png", "unused.png"} {
				if err := os.WriteFile(filepath.Join(u.c.Dir, name), wide[:33], 0600); err != nil {
					t.Fatal(err)
				}
			}
			const draft = "broken.png unused.png"
			u.submit(draft)
			stale := nextUploadEvent(t, u)
			u.key(key)
			finishImageTurn(t, u)
			if len(u.uploads) != 1 || u.editor.Text != draft {
				t.Fatal("didn't discard waiting file captures on withdrawal")
			}
			before := len(u.log)
			u.addImage(wide)
			stale.done()
			nextUploadEvent(t, u).done()
			if len(u.log) != before || len(u.uploads) != 0 || u.images["[Image #1]"] == "" {
				t.Fatal("withdrawn files produced an error or delayed the next paste")
			}
		})
	}
}

func TestFailedUploadShiftsLaterHistory(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.addImage(previewPNG(t, 2304, 30)[:33])
	u.key(termui.Enter)
	u.recall(0)
	u.editor.Set("")
	u.addImage(shotB)
	u.key(termui.Enter)
	u.key("\x12") // history picker is open when the first row disappears
	nextUploadEvent(t, u).done()
	u.key(termui.Enter)
	if u.editor.Text != "" || len(u.history) != 1 || u.historyAt != 1 || len(u.historyImages[0]) != 1 {
		t.Fatal("failed upload shifted the active selection or lost history", u.history, u.editor.Text)
	}
	u.key(termui.Esc)
	finishImageTurn(t, u)
	u.recall(0)
	images := u.compose(u.editor.Text).Images
	if len(images) != 1 || images[0].String("image_url") != model.DataURL(shotB) {
		t.Fatal("lost the later attachment on recall")
	}
}

func TestRejectedPathsCountTowardCaptureLimit(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	var paths []string
	for i := 0; i <= 2*maxAttachments; i++ {
		name := string(rune('a'+i)) + ".png"
		data := []byte("not an image")
		if i == 2*maxAttachments {
			data = shotA
		}
		if err := os.WriteFile(filepath.Join(u.c.Dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
	}
	if m := u.compose(strings.Join(paths, " ")); len(m.Images) != 0 || !strings.Contains(u.flash, "16") {
		t.Fatal("unbounded file capture after rejected images", u.flash)
	}
}

func TestReadyPromptDoesNotWaitForNextPaste(t *testing.T) {
	u, requests := uploadSession(t)
	wide := previewPNG(t, 2304, 30)
	u.addImage(wide)
	u.key(termui.Enter)
	first := nextUploadEvent(t, u)
	u.addImage(wide)
	u.key(termui.Enter)
	// The next resize cannot finish until the first request is on the wire.
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	resize := u.uploads[1].resize
	u.uploads[1].resize = func() ([]byte, error) {
		<-release
		return resize()
	}
	first.done()
	nextUploadEvent(t, u).done()
	select {
	case req := <-requests:
		items := req.Objects("input")
		if !strings.Contains(model.Text(items[len(items)-1]["content"]), "[Image #1]") {
			t.Fatal("wrong first request")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first message waited for later upload")
	}
	close(release)
	finishImageTurn(t, u)
	if len(u.s.Prompts()) != 2 || !strings.Contains(u.s.Prompts()[1], "[Image #2]") {
		t.Fatal("lost second prompt", u.s.Prompts())
	}
}

func TestDiscardPasteQueue(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	wide := previewPNG(t, 2304, 30)
	for range 3 {
		u.addImage(wide)
	}
	u.key("\x03")
	if len(u.uploads) != 1 || len(u.images) != 0 {
		t.Fatal("discarded images still in resize queue")
	}
	u.addImage(wide)
	nextUploadEvent(t, u).done()
	nextUploadEvent(t, u).done()
	if u.images["[Image #4]"] == "" || len(u.images) != 1 {
		t.Fatal("discarded jobs delayed or replaced new image")
	}
}

func TestLatePasteFailure(t *testing.T) {
	broken := previewPNG(t, 2304, 30)[:33]
	for _, how := range []string{"withdraw", "escape", "selected", "edited"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			u.history, u.historyAt = []string{"previous"}, 1
			u.addImage(broken)
			u.key(termui.Enter)
			failed := nextUploadEvent(t, u)
			switch how {
			case "withdraw":
				u.key(termui.Up)
				finishImageTurn(t, u)
			case "escape":
				u.key(termui.Esc)
				finishImageTurn(t, u)
			case "selected", "edited":
				u.editor.Set("saved draft")
				u.key(termui.Up)
				if how == "edited" {
					u.editor.Insert("new text")
				}
			}
			failed.done()
			finishImageTurn(t, u)
			if !slices.Equal(u.history, []string{"previous"}) || imageMarker.MatchString(u.editor.Text) {
				t.Fatal("failed paste left a phantom prompt", u.history, u.editor.Text)
			}
			if how == "edited" && !strings.Contains(u.editor.Before(), "new text") {
				t.Fatal("lost concurrent edits", u.editor.Text)
			}
			if how == "selected" || how == "edited" {
				u.key(termui.Down)
				if u.editor.Text != "saved draft" {
					t.Fatal("lost draft while navigating failed prompt", u.editor.Text)
				}
			}
			u.key(termui.Up)
			if u.editor.Text != "previous" {
				t.Fatal("previous prompt unreachable")
			}
		})
	}
}

func TestFailedPasteDoesNotExposeCommand(t *testing.T) {
	broken := previewPNG(t, 2304, 30)[:33]
	for _, suffix := range []string{"/quit", "!literal"} {
		u := sessionApp(t, "http://127.0.0.1:1")
		u.addImage(broken)
		u.key("\x7f") // remove the marker's trailing space
		u.editor.Insert(suffix)
		nextUploadEvent(t, u).done()
		if u.editor.Before() != " "+suffix || u.editor.After() != "" {
			t.Fatal("paste failure changed command interpretation", u.editor.Text)
		}
	}
}

func TestRejectedPasteDoesNotOwnLiteralMarkers(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.history, u.historyAt = []string{"older"}, 1
	const literal = "keep [Image #1] [Image #2]"
	u.editor.Set(literal)
	u.key(termui.Up)
	u.addImage(previewPNG(t, 2304, 30)[:33])
	if !strings.Contains(u.editor.Text, "[Image #3]") {
		t.Fatal("paste bound a saved literal", u.editor.Text)
	}
	nextUploadEvent(t, u).done()
	if len(u.images) != 0 || len(u.compose("[Image #3]").Images) != 0 {
		t.Fatal("rejected image remained bound")
	}
	u.key(termui.Down)
	if u.editor.Text != literal {
		t.Fatal("literal draft changed", u.editor.Text)
	}
}

func TestRejectedHistorySelectionKeepsNextPrompt(t *testing.T) {
	u, _ := uploadSession(t)
	u.addImage(previewPNG(t, 2304, 30)[:33])
	u.key(termui.Enter)
	u.submit("later")
	u.editor.Set("saved")
	u.key(termui.Up)
	u.key(termui.Up)
	finishImageTurn(t, u)
	u.key(termui.Down)
	if u.editor.Text != "later" {
		t.Fatal("Down skipped next prompt", u.editor.Text)
	}
	u.key(termui.Down)
	if u.editor.Text != "saved" {
		t.Fatal("Down lost saved draft", u.editor.Text)
	}
}

func TestRecoveredExpandedPasteStaysLiteral(t *testing.T) {
	for _, key := range []string{termui.Up, termui.Esc} {
		u := sessionApp(t, "http://127.0.0.1:1")
		if err := os.WriteFile(filepath.Join(u.c.Dir, "shot.png"), previewPNG(t, 2304, 30), 0600); err != nil {
			t.Fatal(err)
		}
		body := "!literal\nshot.png" + strings.Repeat("\nline", 20)
		u.key(termui.Paste + body)
		u.key(termui.Enter)
		if len(u.queued) != 1 || !strings.HasPrefix(u.queued[0].Text, body) {
			t.Fatal("expanded model text changed")
		}
		u.key(key)
		finishImageTurn(t, u)
		if !strings.HasPrefix(u.editor.Text, " "+body) {
			t.Fatal("exposed a command on withdrawal", u.editor.Text)
		}
	}
}

func TestPasteKeyAvoidsRecoverableText(t *testing.T) {
	wide := previewPNG(t, 2304, 30)
	for _, kind := range []string{"failed", "deleted"} {
		t.Run(kind, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			if err := os.WriteFile(filepath.Join(u.c.Dir, "shot.png"), wide, 0600); err != nil {
				t.Fatal(err)
			}
			const original = "keep [Image #1] shot.png"
			u.submit(original)
			file := nextUploadEvent(t, u)
			if kind == "failed" {
				u.addImage(wide[:33])
			} else {
				u.addImage(wide)
				u.key("\x7f")
				u.key("\x7f")
			}
			u.key(termui.Esc)
			finishImageTurn(t, u)
			file.done()
			nextUploadEvent(t, u).done()
			if strings.TrimSpace(u.editor.Text) != original || len(u.compose("[Image #1]").Images) != 0 {
				t.Fatal("paste changed a literal in the withdrawn prompt", u.editor.Text)
			}
		})
	}
	t.Run("collapsed", func(t *testing.T) {
		u, _ := uploadSession(t)
		text := "keep [Image #1]" + strings.Repeat("\nline", 20)
		u.key(termui.Paste + text)
		u.addImage(wide[:33])
		u.key(termui.Enter)
		finishImageTurn(t, u)
		if len(u.s.Prompts()) != 1 || strings.TrimSpace(u.s.Prompts()[0]) != text {
			t.Fatal("failed paste changed a collapsed literal", u.s.Prompts())
		}
	})
}

func TestRecallWhileAnotherPasteIsPending(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	wide := previewPNG(t, 2304, 30)
	u.addImage(wide[:33])
	u.addImage(wide)
	u.key(termui.Enter)
	nextUploadEvent(t, u).done()
	u.key("\x10") // recall, rather than withdraw with Up
	if strings.TrimSpace(u.editor.Text) != "[Image #2]" || !preparingImages(u.compose(u.editor.Text).Images) {
		t.Fatal("failed slot displaced the remaining paste on recall", u.editor.Text)
	}
	u.key(termui.Esc)
	finishImageTurn(t, u)
}

func TestRejectedPasteClearsSavedDraftSpace(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.history, u.historyAt = []string{"older"}, 1
	broken := previewPNG(t, 2304, 30)[:33]
	u.addImage(broken)
	u.key(termui.Up)
	nextUploadEvent(t, u).done()
	u.key(termui.Down)
	u.editor.Insert("!!private")
	if u.editor.Text != "!!private" {
		t.Fatal("invisible whitespace turned private input into a prompt", u.editor.Text)
	}
	u.editor.Set("caption")
	u.editor.At = 0
	u.addImage(broken)
	nextUploadEvent(t, u).done()
	if u.editor.Before() != " " || u.editor.After() != "caption" {
		t.Fatal("rejection moved cursor in nonempty draft", u.editor.At, u.editor.Text)
	}
}

func TestRejectedInitialPasteKeepsShellInterleaving(t *testing.T) {
	u, requests := uploadSession(t)
	u.addImage(previewPNG(t, 2304, 30)[:33])
	u.key(termui.Enter)
	u.queueShell(agent.ShellOutput{Output: "before-A"})
	u.submit("A")
	u.queueShell(agent.ShellOutput{Output: "after-A"})
	u.submit("B")
	finishImageTurn(t, u)
	if len(requests) != 1 || !slices.Equal(u.s.Prompts(), []string{"A", "B"}) {
		t.Fatal("surviving prompts were merged or lost", u.s.Prompts())
	}
	items := (<-requests).Objects("input")
	for i, want := range []string{"before-A", "A", "after-A", "B"} {
		if got := model.Text(items[len(items)-4+i]["content"]); !strings.Contains(got, want) {
			t.Fatalf("input %d: want %q, got %q", i, want, got)
		}
	}
}

func TestInterruptKeepsCommandSeparateFromPendingPaste(t *testing.T) {
	wide := previewPNG(t, 2304, 30)
	for _, outcome := range []string{"failed before restore", "failed after restore", "success"} {
		t.Run(outcome, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			data := wide[:33]
			if outcome == "success" {
				data = wide
			}
			u.addImage(data)
			u.key(termui.Enter)
			completion := nextUploadEvent(t, u)
			u.editor.Set("!!private")
			u.key(termui.Esc)
			if outcome == "failed before restore" {
				completion.done()
			}
			finishImageTurn(t, u)
			if outcome != "failed before restore" {
				completion.done()
			}
			if outcome == "success" {
				u.key(termui.Up)
				if len(u.compose(u.editor.Text).Images) != 1 {
					t.Fatal("interrupted prompt not recoverable", u.editor.Text)
				}
				u.key(termui.Down)
			}
			if u.editor.Text != "!!private" {
				t.Fatal("private command became part of the prompt", u.editor.Text)
			}
		})
	}
}

func TestWithdrawReadyInitialPreservesShellBeforeReplacement(t *testing.T) {
	u, requests := uploadSession(t)
	u.addImage(previewPNG(t, 2304, 30))
	u.key(termui.Enter)
	u.queueShell(agent.ShellOutput{Output: "before-replacement"})
	nextUploadEvent(t, u).done() // ready, but preparation has not settled
	finish := nextUploadEvent(t, u)
	u.key(termui.Up)
	u.editor.Insert("replacement")
	u.key(termui.Enter)
	finish.done()
	finishImageTurn(t, u)
	if len(requests) != 1 {
		t.Fatal("unexpected requests", len(requests))
	}
	items := (<-requests).Objects("input")
	if !strings.Contains(model.Text(items[len(items)-2]["content"]), "before-replacement") ||
		!strings.HasSuffix(model.Text(items[len(items)-1]["content"]), "replacement") {
		t.Fatal("withdrawal reordered the shell result")
	}
}

func TestInterruptedMixedPromptKeepsLiveBindingsAndCommand(t *testing.T) {
	wide := previewPNG(t, 2304, 30)
	for _, when := range []string{"before recall", "after recall", "failed after recall", "failed before recall"} {
		t.Run(when, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			if err := os.WriteFile(filepath.Join(u.c.Dir, "shot.png"), shotA, 0600); err != nil {
				t.Fatal(err)
			}
			want := 3
			data := wide
			if strings.HasPrefix(when, "failed") {
				data, want = wide[:33], 2
			}
			u.addImage(shotB)
			u.editor.Insert("compare shot.png with ")
			u.addImage(data)
			u.key(termui.Enter)
			completion := nextUploadEvent(t, u)
			const command = "!!printf '%s' '[Image #2]'"
			u.editor.Set(command)
			u.key(termui.Esc)
			finishImageTurn(t, u)
			if strings.HasSuffix(when, "before recall") {
				completion.done()
			}
			u.key(termui.Up)
			if strings.HasSuffix(when, "after recall") {
				completion.done()
			}
			u.pruneDrafts()
			if len(u.compose(u.editor.Text).Images) != want || strings.Contains(u.editor.Text, "[reattach") {
				t.Fatal("lost an interrupted paste alongside a path", u.editor.Text)
			}
			u.key(termui.Down)
			if u.editor.Text != command {
				t.Fatal("late rejection edited literal command text", u.editor.Text)
			}
		})
	}
}

func TestRejectedPasteInAbsolutePathPrompt(t *testing.T) {
	u, _ := uploadSession(t)
	u.editor.Set("/tmp/main.go compare ")
	u.addImage(shotB)
	u.addImage(previewPNG(t, 2304, 30)[:33])
	nextUploadEvent(t, u).done()
	if strings.Contains(u.editor.Text, "[Image #2]") {
		t.Fatal("absolute path treated as a literal command", u.editor.Text)
	}
	u.key(termui.Enter)
	finishImageTurn(t, u)
	u.key(termui.Up)
	images := u.compose(u.editor.Text).Images
	if len(images) != 1 || strings.Contains(u.editor.Text, "[reattach") {
		t.Fatal("lost the good paste after rejection", u.editor.Text)
	}
}
