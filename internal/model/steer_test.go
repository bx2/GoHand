package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
)

// Deliberately larger than the socket's initial write buffer. The caption
// can't identify which message was committed: both screenshots use it.
func TestImageSteerMixedAcks(t *testing.T) {
	makeSteer := func(id int, payload string) Steer {
		return Steer{ID: id, Text: "look at this", Images: []Item{{"type": "input_image", "image_url": DataURL([]byte("\x89PNG\r\n\x1a\n" + payload)), "detail": "auto"}}}
	}
	first, second := makeSteer(1, "before"), makeSteer(2, strings.Repeat("after", 130000))
	var cl *Client
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		var create Item
		if ws.ReadJSON(&create) != nil || create["type"] != "response.create" {
			t.Error("no create")
			return
		}
		if !cl.Steering.Send(first) || !cl.Steering.Send(second) {
			t.Error("early steer not queued")
			return
		}
		ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "parent"}})
		for _, expected := range []Steer{first, second} {
			var s Item
			if err := ws.ReadJSON(&s); err != nil || len(s.Objects("input")) != 1 || s["previous_response_id"] != "parent" {
				t.Error("missing steer", err)
				return
			}
			p := s.Objects("input")[0].Objects("content")
			if len(p) != 2 || p[1]["image_url"] != expected.Images[0]["image_url"] {
				t.Error("wrong or truncated steer image")
				return
			}
		}
		for _, id := range []string{"a", "b"} {
			ws.WriteJSON(Item{"type": "response.steer.accepted", "steer": Item{"id": id, "previous_response_id": "parent"}})
		}
		ws.WriteJSON(completed("parent"))
		ws.WriteJSON(Item{"type": "response.steer.failed", "steer": Item{"id": "a", "previous_response_id": "parent", "input": first.input(Request{Config: config.Config{Provider: config.Responses}})}})
		ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "successor"}})
		ws.WriteJSON(completed("successor", Assistant(config.Responses, "ok")))
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := cl.Do(ctx, r)
	if err != nil || !slices.Equal(result.Steered, []int{2}) || len(result.Items) != 2 || cl.Steering.Active() {
		t.Fatal("wrong committed steer", err, result.Steered)
	}
	parts := result.Items[0].Objects("content")
	if len(parts) != 2 || parts[1]["image_url"] != second.Images[0]["image_url"] {
		t.Fatal("kept the wrong image for a repeated caption")
	}
}
