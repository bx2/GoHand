package cli

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
	"gohand/internal/termui"
)

func previewPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func waitThumbnails(t *testing.T, u *app) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		u.frame()
		if !u.loadingThumbnail {
			return
		}
		select {
		case ev := <-u.events:
			if ev.done == nil {
				t.Fatal("unexpected event", ev.kind)
			}
			ev.done()
		case <-deadline:
			t.Fatal("preview did not finish")
		}
	}
}

func TestDraftThumbnailLifecycle(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height = 94, 30
	first, second := previewPNG(t, 400, 200), previewPNG(t, 90, 160)
	u.addImage(first)
	u.addImage(second)
	draft := u.editor.Text
	plain, x, y := u.frame()
	if len(u.placements) != 0 || u.loadingThumbnail {
		t.Fatal("decoded image for a text terminal")
	}
	u.screen.Graphics = true
	u.opts.settings["image_previews"] = false
	noPreview, x2, y2 := u.frame()
	if !slices.Equal(noPreview, plain) || x2 != x || y2 != y || len(u.placements) != 0 || u.loadingThumbnail {
		t.Fatal("opt-out changed the frame")
	}
	delete(u.opts.settings, "image_previews")
	waitThumbnails(t, u)
	rows, x2, y2 := u.frame()
	if x2 != x || y2 != y || len(u.placements) != 2 || !strings.Contains(visibleLines(rows), draft[:len(draft)-1]) || strings.Contains(strings.Join(rows, ""), "\x1b_G") {
		t.Fatal("preview leaked into editor text or moved cursor")
	}
	for _, p := range u.placements {
		if p.Y+p.Rows != y || p.Y < u.viewport || p.Rows > 5 {
			t.Fatal("preview overlaps content", p)
		}
	}
	m := u.compose(draft)
	if len(m.Images) != 2 || m.Images[0]["image_url"] != model.DataURL(first) || m.Images[1]["image_url"] != model.DataURL(second) {
		t.Fatal("preview changed original attachments")
	}
	cached := u.placements[0].Image
	u.key("\x7f")
	u.key("\x7f")
	u.frame()
	if len(u.placements) != 1 || u.placements[0].Image != cached {
		t.Fatal("deleted wrong preview")
	}
	u.work("Busy", func(ctx context.Context) completion { <-ctx.Done(); return nil })
	defer u.interrupt()
	u.key(termui.Enter)
	u.frame()
	if len(u.placements) != 0 || len(u.queued) != 1 {
		t.Fatal("sent image remained in preview")
	}
	u.key(termui.Up)
	u.frame()
	if len(u.placements) != 1 || u.placements[0].Image != cached || u.loadingThumbnail || u.editor.Text != "[Image #1] " {
		t.Fatal("recall did not restore preview")
	}
	u.key(termui.Esc)
	finishImageTurn(t, u)
	u.key("\x06")
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("preview in search")
	}
	u.key(termui.Esc)
	u.ask("secret", "", "", true, func(string) {})
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("preview on panel")
	}
	u.panel = nil
	u.editor.Set("")
	u.frame()
	if len(u.placements) != 0 {
		t.Fatal("preview remained after clear")
	}
}

func TestDraftThumbnailsFallbackAndResize(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Graphics = 100, 30, true
	u.addImage(shotA) // PNG signature but no decodable pixels.
	waitThumbnails(t, u)
	if len(u.placements) != 0 || len(u.compose(u.editor.Text).Images) != 1 {
		t.Fatal("failed preview affected sending")
	}
	u.editor.Set("")
	for i := range maxAttachments {
		u.addImage(previewPNG(t, 40+i*20, 55))
	}
	u.editor.Insert("[Image #2] [Image #500] ")
	waitThumbnails(t, u)
	if len(u.placements) != maxAttachments {
		t.Fatal("wrong image count", len(u.placements))
	}
	for _, h := range []int{8, 12, 16, 24, 40} {
		for _, w := range []int{12, 34, 52, 80, 110, 150} {
			u.screen.Width, u.screen.Height = w, h
			rows, x, y := u.frame()
			if len(rows) != h || x >= w || y >= h || y < 0 {
				t.Fatal(w, h, x, y)
			}
			if (w < 40 || h < 12) && len(u.placements) != 0 {
				t.Fatal("should fall back to markers", w, h)
			}
			end := 0
			for _, p := range u.placements {
				if p.X < end || p.X+p.Columns > w || p.Y < u.viewport || p.Y+p.Rows > y {
					t.Fatal(w, h, p)
				}
				end = p.X + p.Columns
			}
		}
	}
}

func TestDraftThumbnailSessionSwitch(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Graphics = 100, 30, true
	u.addImage(previewPNG(t, 200, 100))
	u.frame()
	if !u.loadingThumbnail {
		t.Fatal("no background decode")
	}
	u.submit("/new")
	u.addImage(previewPNG(t, 100, 200))
	waitThumbnails(t, u)
	if len(u.placements) != 1 || u.placements[0].Columns >= 2*u.placements[0].Rows {
		t.Fatal("preview from previous session")
	}
}
