package agent

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestViewImage(t *testing.T) {
	a, req := conversation(t, nil, []Item{agentCall("view_image", "look", Item{"path": "shot.png"})}, []Item{say("seen")}, []Item{say("still visible")})
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 10, 10))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.Config.Dir, "shot.png")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "inspect")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(a.prompt, "To view an image, add") || !strings.Contains(a.prompt, "view_image") {
		t.Fatal("wrong image instructions")
	}
	for _, name := range []string{session.TranscriptFile, session.HistoryFile} {
		raw := files.Text(a.Session.File(name))
		if strings.Contains(raw, "base64,") || !strings.Contains(raw, "gohand-image:") {
			t.Fatal("expected snapshot only", name)
		}
	}
	resumed, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	submit(t, resumed, "check again")
	for _, body := range (*req)[1:] {
		found := false
		for _, it := range body.Objects("input") {
			if model.AnswerID(it) == "look" && strings.Contains(obj.Compact(it["output"]), model.DataURL(buf.Bytes())) {
				found = true
			}
		}
		if !found {
			t.Fatal("missing native image result")
		}
	}
}

func TestViewImageBadArguments(t *testing.T) {
	a, _ := conversation(t, nil)
	for _, args := range []Item{{}, {"path": " "}, {"path": "x", "detail": false}, {"path": "x", "detail": "low"}, {"path": "x", "unexpected": true}, {"path": "missing.png"}} {
		if img, msg := a.viewImage(args); img != nil || !strings.HasPrefix(msg, "view_image:") {
			t.Fatal(args, msg)
		}
	}
}
