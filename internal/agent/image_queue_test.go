package agent

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"gohand/internal/model"
)

func TestQueuedImageFailureKeepsEarlierCapture(t *testing.T) {
	a, _ := conversation(t, Item{"image_max_bytes": 1024})
	defer a.Close()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	// The first PNG can be re-encoded without its padding. The second
	// passed the old size check but is truncated and cannot be decoded.
	queue := func(data []byte) QueuedInput {
		url := model.DataURL(append(data, make([]byte, 1024)...))
		return a.Queue(Message{Text: "look", Images: []Item{{"type": "input_image", "image_url": url}}})
	}
	first := queue(b.Bytes())
	bad := queue(b.Bytes()[:8:8])
	if a.addPendingInput(t.Context()) || !a.InputHeld() || len(a.Session.Prompts()) != 0 {
		t.Fatal("delivered part of a rejected batch")
	}
	if q, ok := a.Unqueue(bad.ID); !ok || !q.Restore || q.ImageErr == nil {
		t.Fatal("failed attachment was not held for review")
	}
	if q, ok := a.Unqueue(first.ID); !ok || q.Images[0]["image_url"] != first.Images[0]["image_url"] {
		t.Fatal("a failed batch replaced the earlier capture")
	}
}
