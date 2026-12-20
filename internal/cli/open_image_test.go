package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/model"
	"gohand/internal/termui"
)

func mockOpener(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "opened")
	t.Setenv("TEST_OPEN", log)
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n[ \"$#\" = 1 ] || exit 1\nprintf '%s' \"$1\" > \"$TEST_OPEN\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestClickAttachment(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height = 100, 40
	u.screen.Graphics, u.screen.Mouse = true, true
	log := mockOpener(t)
	t.Setenv("TMPDIR", t.TempDir())
	draft, other := previewPNG(t, 810, 500), previewPNG(t, 90, 160)
	u.addImage(draft)
	u.addImage(other)
	u.editor.Insert("caption")
	saved := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(other)}})
	u.observe("user", Item{"text": "a saved screenshot [Image #1]", "attachments": saved})
	waitThumbnails(t, u)
	if len(u.placements) != 3 {
		t.Fatal("wrong image count", u.placements)
	}
	p, q, r := u.placements[0], u.placements[1], u.placements[2]
	click := func(p termui.Placement) { mouseAt(u, "down", p.X, p.Y); mouseAt(u, "up", p.X, p.Y) }
	mouseAt(u, "down", p.X, p.Y)
	mouseAt(u, "move", p.X+1, p.Y)
	mouseAt(u, "up", p.X, p.Y)
	mouseAt(u, "down", p.X, p.Y)
	mouseAt(u, "up", q.X, q.Y)
	mouseAt(u, "down", p.X+p.Columns, p.Y)
	mouseAt(u, "up", p.X+p.Columns, p.Y)
	u.screen.Mouse = false
	click(p)
	u.screen.Mouse = true
	u.panel = &termui.Panel{}
	click(p)
	u.panel = nil
	t.Setenv("SSH_TTY", "/dev/example")
	click(p)
	t.Setenv("SSH_TTY", "")
	if u.imageTemp != "" || !strings.Contains(u.flash, "SSH") {
		t.Fatal("ignored mouse rules", u.flash)
	}
	u.flash = ""
	wait := func() {
		t.Helper()
		select {
		case ev := <-u.events:
			ev.done()
		case <-time.After(4 * time.Second):
			t.Fatal("opener blocked")
		}
	}
	check := func(p termui.Placement, want []byte) string {
		t.Helper()
		click(p)
		wait()
		path, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err, u.flash)
		}
		os.Remove(log)
		b, err := os.ReadFile(string(path))
		if err != nil || !bytes.Equal(b, want) || filepath.Ext(string(path)) != ".png" {
			t.Fatal("did not open exact attachment", err, u.flash)
		}
		if stat, _ := os.Stat(string(path)); stat.Mode().Perm()&0077 != 0 {
			t.Fatal("not a private file")
		}
		return string(path)
	}
	tmp := check(p, draft)
	if filepath.Dir(tmp) != u.imageTemp {
		t.Fatal("draft stored permanently")
	}
	path := check(r, other)
	if filepath.Dir(path) != u.s.File("image-blobs") || check(q, other) != path {
		t.Fatal("did not reuse stored attachment")
	}
	if u.editor.Text != "[Image #1] [Image #2] caption" || u.busy() {
		t.Fatal("click affected editor or started turn")
	}
	if err := os.WriteFile(path, draft, 0600); err != nil {
		t.Fatal(err)
	}
	click(r)
	wait()
	if _, err := os.Stat(log); !os.IsNotExist(err) || !strings.Contains(u.flash, "Couldn't open") {
		t.Fatal("opened tampered snapshot", u.flash)
	}
	u.quitting = true
	u.run()
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("left draft file behind")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("removed session attachment", err)
	}
}

func TestDeliveredPreviewUsesDraftPixels(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Graphics = 100, 30, true
	u.addImage(previewPNG(t, 180, 90))
	waitThumbnails(t, u)
	before := u.placements[0].Image
	draft := u.editor.Text
	u.queue(draft, u.compose(draft))
	u.editor.Set("")
	msg := u.a.TakePending()[0]
	refs := model.SnapshotParts(u.s.Path, msg.Images)
	u.observe("delivered", Item{"text": msg.Text, "queue_id": msg.ID, "attachments": refs})
	u.frame()
	if len(u.queued) != 0 || u.loadingThumbnail || len(u.placements) != 1 || u.placements[0].Image != before || u.placements[0].Y >= u.viewport {
		t.Fatal("redrew a delivered draft instead of moving it")
	}
}

func TestClickImageMarkers(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Mouse = true
	u.screen.Width, u.screen.Height = 70, 35
	t.Setenv("TMPDIR", t.TempDir())
	log := mockOpener(t)
	draft, other := previewPNG(t, 20, 45), previewPNG(t, 45, 20)
	u.addImage(draft)
	saved := model.SnapshotParts(u.s.Path, []Item{{"type": "input_image", "image_url": model.DataURL(other)}})
	u.observe("user", Item{"text": "saved [Image #1]", "attachments": saved})
	u.push("assistant", "not saved [Image #1]")
	u.push("user", "literal [Image #1]")
	rows, _, _ := u.frame()
	var hits int
	for y, row := range rows {
		left, _, ok := strings.Cut(ansi.Strip(row), "[Image #1]")
		if !ok {
			continue
		}
		x := ansi.StringWidth(left) + 4
		if strings.Contains(left, "not saved") || strings.Contains(left, "literal") {
			if u.targetAt(x, y) != (clickTarget{}) {
				t.Fatal("opened literal marker", left)
			}
			continue
		}
		want := draft
		if strings.Contains(left, "saved") {
			want = other
		}
		mouseAt(u, "down", x, y)
		u.frame()
		mouseAt(u, "up", x, y)
		select {
		case ev := <-u.events:
			ev.done()
		case <-time.After(3 * time.Second):
			t.Fatal("marker did not open", left)
		}
		path, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err, u.flash)
		}
		got, err := os.ReadFile(string(path))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("wrong image", err)
		}
		hits++
	}
	if hits != 2 || u.loadingThumbnail || len(u.placements) != 0 {
		t.Fatal("marker-only mode", hits)
	}
}
