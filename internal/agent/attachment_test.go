package agent

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestAttachmentStorage(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("one")}, []Item{say("two")})
	a.EnableTracing()
	data := []byte("\x89PNG\r\n\x1a\nexample")
	url := model.DataURL(data)
	img := Item{"type": "input_image", "detail": "auto", "image_url": url}
	msg := Message{Text: "twice", Images: []Item{img, img}}
	if result := a.Submit(t.Context(), msg, false); !result.OK() {
		t.Fatal(result)
	}
	s := a.Session
	if img["image_url"] != url || strings.Count(obj.Compact((*req)[0]), url) != 2 {
		t.Fatal("lost duplicate attachment or modified caller")
	}
	ref := s.Visible()[0].Objects("attachments")[0].String("image_url")
	if !strings.HasPrefix(ref, "gohand-image:") {
		t.Fatal("not stored as session reference")
	}
	resumed, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	resumed.EnableTracing()
	resumed.Terminal = true
	if result := resumed.Submit(t.Context(), msg, false); !result.OK() {
		t.Fatal(result)
	}
	if strings.Count(obj.Compact((*req)[1]), url) != 4 {
		t.Fatal("lost image after resume")
	}
	blobs, err := os.ReadDir(s.File("image-blobs"))
	if err != nil || len(blobs) != 1 {
		t.Fatal("expected one image file", len(blobs), err)
	}
	for _, name := range []string{session.HistoryFile, session.TranscriptFile, session.RecoveryFile} {
		raw := files.Text(s.File(name))
		if strings.Contains(raw, "base64,") || !strings.Contains(raw, ref) {
			t.Fatal("not stored by reference", name)
		}
	}
	count := 0
	_, err = s.WalkTrace(func(e session.TraceEntry) {
		if !e.Verified() || obj.Compact(e.Body()) != obj.Compact((*req)[count]) {
			t.Error("request did not rebuild exactly")
		}
		count++
	})
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if strings.Count(s.Report(true), url) != 4 {
		t.Fatal("HTML export lost images")
	}
	fork, err := s.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(s.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	if b, _, err := model.Attachment(fork.Path, ref); err != nil || !bytes.Equal(b, data) || strings.Count(fork.Report(true), url) != 4 {
		t.Fatal("fork depends on original session", err)
	}
	_, err = s.WalkTrace(func(e session.TraceEntry) {
		if e.Verified() {
			t.Error("verified request with missing snapshot")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInlineTranscriptEditAndCheckpoint(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("before")}, []Item{say("after")})
	submit(t, a, "initial")
	url := model.DataURL([]byte("\x89PNG\r\n\x1a\ninline screenshot"))
	edited := []Item{model.User(a.Config.Provider, []Item{model.Input("edited"), {"type": "input_image", "detail": "high", "image_url": url}})}
	s := a.Session
	if err := files.WriteJSON(s.File(session.TranscriptFile), Item{"items": edited}); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "next")
	if len(*req) != 2 || obj.Compact((*req)[1].Objects("input")[0]) != obj.Compact(edited[0]) {
		t.Fatal("edited wire message changed")
	}
	for _, name := range []string{session.TranscriptFile, session.RecoveryFile} {
		raw := files.Text(s.File(name))
		if strings.Contains(raw, "base64,") || !strings.Contains(raw, "gohand-image:") {
			t.Fatalf("%s did not use a blob", name)
		}
	}
	fresh, err := session.Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.State.Pending || fresh.Status != "idle" || fresh.State.Hash != sum([]byte(files.Text(s.File(session.TranscriptFile)))) {
		t.Fatal("final checkpoint did not match saved transcript")
	}
	if err := a.Rewind(1); err != nil {
		t.Fatal(err)
	}
	if got := model.Outgoing(a.Config.Provider, s.Path, a.Items()); obj.Compact(got[0]) != obj.Compact(edited[0]) {
		t.Fatal("rewind lost image")
	}
}
