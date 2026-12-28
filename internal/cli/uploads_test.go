package cli

import (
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

func TestUploadCapturesFilesInOrder(t *testing.T) {
	wide, tall := previewPNG(t, 2304, 50), previewPNG(t, 50, 2304)
	for _, start := range []string{"idle", "worker finishing"} {
		t.Run(start, func(t *testing.T) {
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
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			defer u.interrupt()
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
		})
	}
}
