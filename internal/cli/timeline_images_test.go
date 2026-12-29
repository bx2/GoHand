package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/termui"
)

func TestTimelineImagesSendAndResume(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{model.Assistant(config.Responses, "got them")}})
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	u.screen.Width, u.screen.Height, u.screen.Graphics = 92, 40, true
	png := previewPNG(t, 300, 170)
	u.editor.Set("compare ")
	u.addImage(png)
	u.addImage(png)
	waitThumbnails(t, u)
	before := slices.Clone(u.placements)
	if len(before) != 2 {
		t.Fatal("missing draft images")
	}
	u.key(termui.Enter)
	defer u.interrupt()
	check := func() {
		t.Helper()
		rows, x, y := u.frame()
		if len(u.placements) != 2 || u.placements[0].Image == u.placements[1].Image || u.loadingThumbnail {
			t.Fatal("identical attachments did not get separate placements", u.placements)
		}
		p, q := u.placements[0], u.placements[1]
		if p.X != 3 || p.X+p.Columns >= q.X || p.Y != q.Y || p.Y < 1 || !strings.Contains(ansi.Strip(rows[p.Y-1]), "compare [Image #1] [Image #2]") || p.Y+p.Rows > u.viewport || x != 2 || y != u.screen.Height-3 {
			t.Fatalf("unexpected placement %+v %+v in %s", p, q, visibleLines(rows))
		}
		if strings.Contains(strings.Join(rows, ""), "\x1b_G") {
			t.Fatal("graphics escaped into the text layout")
		}
	}
	check()
	for _, p := range u.placements {
		if p.Image != before[0].Image && p.Image != before[1].Image {
			t.Fatal("decoded sent preview twice")
		}
	}
	finishImageTurn(t, u)
	check()
	u.open(u.s, false, false)
	if len(u.images) != 0 {
		t.Fatal("injected old attachments into draft")
	}
	waitThumbnails(t, u)
	check()
	u.addImage(previewPNG(t, 80, 220)) // marker numbers can repeat in a resumed session
	waitThumbnails(t, u)
	if len(u.placements) != 3 || u.placements[0].Y < u.viewport || u.placements[0].Columns >= u.placements[1].Columns {
		t.Fatal("draft and history got mixed up", u.placements)
	}
	u.editor.Set("")
	u.submit("/new")
	waitThumbnails(t, u)
	if len(u.placements) != 0 || requests.Load() != 1 {
		t.Fatal("stale image or extra model call", u.placements, requests.Load())
	}
}

func TestTimelineImagesScroll(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Graphics = 100, 30, true
	for range 15 {
		u.say("earlier")
	}
	img := Item{"type": "input_image", "image_url": model.DataURL(previewPNG(t, 300, 180))}
	u.observe("delivered", Item{"text": "sent [Image #1]", "queued": true, "steered": true, "queue_id": 2, "attachments": []Item{img}})
	u.push("assistant", "answer")
	for range 15 {
		u.say("later")
	}
	u.frame()
	if len(u.placements) != 0 || u.loadingThumbnail {
		t.Fatal("decoded offscreen")
	}
	before := u.bodyLines
	u.messageJump(false)
	waitThumbnails(t, u)
	if u.bodyLines != before || len(u.placements) != 1 || u.placements[0].Y != 1 || u.placements[0].Rows != 5 {
		t.Fatal("message jump or layout changed", before, u.bodyLines, u.placements)
	}
	preview := u.placements[0].Image
	start := u.selection.top
	u.screen.Width, u.screen.Height = 72, 24
	u.frame()
	if u.selection.top != start || len(u.placements) != 1 || u.placements[0].Y != 1 || u.placements[0].Rows != 4 {
		t.Fatal("resizing scrolled the attachment away", start, u.selection.top, u.placements)
	}
	u.screen.Width, u.screen.Height = 100, 30
	u.frame()
	u.selection.start, u.selection.tip = cell{start, 3}, cell{start + 7, 80}
	if text := u.selection.selected(); text != "sent [Image #1]\nanswer" {
		t.Fatalf("wrong selection %q", text)
	}
	u.selection.clear()
	u.scroll -= 3
	u.frame()
	if len(u.placements) != 1 || u.placements[0].Y != 0 || u.placements[0].Rows != 3 {
		t.Fatal("wrong top crop", u.placements)
	}
	u.scroll += u.viewport - 1
	rows, _, _ := u.frame()
	if len(u.placements) != 1 || u.placements[0].Y+u.placements[0].Rows != u.viewport-1 || !strings.Contains(rows[u.viewport-1], "newer lines") {
		t.Fatal("covered scroll hint", u.placements)
	}
	u.key(termui.End)
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("offscreen image still displayed")
	}
	u.key("\x06")
	u.find.Set("sent")
	u.jump(0)
	rows, _, _ = u.frame()
	if len(u.placements) != 1 || u.placements[0].Image != preview || u.loadingThumbnail || !strings.Contains(rows[u.placements[0].Y-1], "sent") {
		t.Fatal("search lost attachment", u.placements)
	}
	u.key(termui.Esc)
	u.reloadHistory()
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("image survived history replacement")
	}
}

func TestTimelineImagesFallback(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height = 90, 30
	att := []Item{{"type": "input_image", "image_url": model.DataURL(previewPNG(t, 100, 100))}}
	u.observe("user", Item{"text": "see [Image #1]", "attachments": att})
	u.push("assistant", "[Image #1]")
	u.push("user", "[Image #1]")
	plain, x, y := u.frame()
	if len(u.sentImages) != 0 || u.loadingThumbnail {
		t.Fatal("prepared images for unsupported terminal")
	}
	u.screen.Graphics = true
	u.opts.settings["image_previews"] = false
	rows, x2, y2 := u.frame()
	if !slices.Equal(plain, rows) || x != x2 || y != y2 || u.loadingThumbnail {
		t.Fatal("opt out changed text frame")
	}
	delete(u.opts.settings, "image_previews")
	waitThumbnails(t, u)
	if len(u.placements) != 1 {
		t.Fatal("used marker text instead of attachments", u.placements)
	}
	u.screen.Height = 9
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("preview in short window")
	}
	u.screen.Height = 30
	u.reloadHistory()
	u.observe("user", Item{"text": "see [Image #1]", "attachments": []Item{{"image_url": "https://invalid/image.png"}, {"image_url": "file:///invalid.png"}, {"image_url": model.DataURL(shotA)}}})
	u.push("assistant", "[Image #1]")
	u.push("user", "[Image #1]")
	waitThumbnails(t, u)
	rows, _, _ = u.frame()
	if !slices.Equal(plain, rows) || len(u.placements) != 0 {
		t.Fatal("broken attachment left blank space")
	}
}
