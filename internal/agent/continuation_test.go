package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestPersistentSocketToolLoop(t *testing.T) {
	a, _ := conversation(t, Item{"model": config.PersistentModel, "reasoning_effort": "persistent", "service_tier": "fast"})
	a.EnableTracing()
	var dials atomic.Int32
	sent := make(chan Item, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		dials.Add(1)
		for i := 1; i <= 5; i++ {
			var req Item
			if err := ws.ReadJSON(&req); err != nil {
				return
			}
			sent <- req
			id := fmt.Sprintf("resp-%d", i)
			output := []Item{say("answer " + id)}
			if i == 1 {
				output = []Item{call("bash-id", "echo once >> count; echo worked"), {"type": "function_call", "namespace": "clock", "name": "curr_time", "call_id": "clock-id", "arguments": "{}"}}
			}
			ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": id}})
			for j, it := range output {
				ws.WriteJSON(Item{"type": "response.output_item.done", "item": it, "output_index": j})
			}
			// The ID can be present only on response.created.
			ws.WriteJSON(Item{"type": "response.completed", "response": Item{"status": "completed", "service_tier": "default", "usage": Item{"input_tokens": 100, "output_tokens": 10}}})
		}
	}))
	defer srv.Close()
	defer a.Client.Close()
	a.Client.Credentials = func(context.Context, config.Config, string) (string, string, error) {
		return "fixture-key", "chatgpt", nil
	}
	a.Config.Steering, a.Config.Base = true, srv.URL
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "run tools")
	deadline := model.UTC(time.Unix(a.Session.State.Deadline, 0))
	submit(t, a, "continue")
	if err := a.Rewind(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "after rewind")
	if err := files.Write(a.Session.File(session.TranscriptFile), []byte(`{"items":[{"type":"message","role":"user","content":"changed context"}]}`)); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "after edit")
	if dials.Load() != 1 || len(sent) != 5 || a.Session.State.Input != 500 || files.Text(a.Config.Dir+"/count") != "once\n" {
		t.Fatal(dials.Load(), len(sent), a.Session.State)
	}
	i := 0
	_, err := a.Session.WalkTrace(func(e session.TraceEntry) {
		i++
		if len(sent) == 0 {
			t.Fatal("extra request in trace")
		}
		req := <-sent
		if !e.Verified() || obj.Compact(e.Body()) != obj.Compact(req) {
			t.Fatalf("trace %d did not match the WebSocket request", i)
		}
		if req["service_tier"] != "priority" || req.Get("reasoning")["effort"] != "disabled" || strings.Count(req.String("instructions"), "<current_time_reminder>") != 1 || i <= 2 && !strings.Contains(req.String("instructions"), deadline) {
			t.Fatalf("wrong speed, reasoning or clock on request %d", i)
		}
		items := req.Objects("input")
		input := obj.Compact(items)
		prev := req.String("previous_response_id")
		switch i {
		case 1:
			if prev != "" || len(items) != 1 || !strings.Contains(input, "run tools") {
				t.Fatal(input)
			}
		case 2:
			if prev != "resp-1" || len(items) != 3 || items[0]["call_id"] != "bash-id" || !strings.Contains(items[0].String("output"), "worked") || items[1]["call_id"] != "clock-id" || !strings.Contains(items[1].String("output"), "UTC") || items[2]["role"] != "developer" {
				t.Fatal(prev, input)
			}
		case 3:
			if prev != "resp-2" || len(items) != 2 || !strings.Contains(input, "continue") {
				t.Fatal(prev, input)
			}
		case 4:
			if prev != "" || !strings.Contains(input, "run tools") || !strings.Contains(input, "worked") || strings.Contains(input, "continue") || !strings.Contains(input, "after rewind") {
				t.Fatal(prev, input)
			}
		case 5:
			if prev != "" || !strings.Contains(input, "changed context") || strings.Contains(input, "run tools") {
				t.Fatal(prev, input)
			}
		}
	})
	if err != nil || i != 5 || strings.Contains(files.Text(a.Session.File(session.HistoryFile)), "fixture-key") {
		t.Fatal(i, err)
	}
}

func TestSocketCompaction(t *testing.T) {
	a, _ := conversation(t, Item{"compaction": Item{"enabled": false, "keep_recent_tokens": 1}})
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{say("short summary")}})
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		n := dials.Add(1)
		for i := 0; ; i++ {
			var req Item
			if err := ws.ReadJSON(&req); err != nil {
				return
			}
			text := "answer"
			if n == 1 && i == 0 {
				text = strings.Repeat("older ", 1500)
			}
			if n == 2 {
				input := obj.Compact(req["input"])
				if req["previous_response_id"] != nil || !strings.Contains(input, "short summary") || strings.Contains(input, "older older") {
					t.Errorf("unexpected context after compaction: %.200s", input)
				}
			}
			ws.WriteJSON(Item{"type": "response.completed", "response": Item{"status": "completed", "id": fmt.Sprintf("r%d", i), "output": []Item{say(text)}}})
		}
	}))
	defer srv.Close()
	defer a.Client.Close()
	a.Config.Steering, a.Config.Base = true, srv.URL
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "old")
	submit(t, a, "new")
	if err := a.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "after compact")
	if dials.Load() != 2 {
		t.Fatal("wrong number of WebSocket connections", dials.Load())
	}
}

func TestSocketPendingSteerAtToolBoundary(t *testing.T) {
	a, _ := conversation(t, nil)
	var dials atomic.Int32
	img := Item{"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo="}
	requeued := false
	a.Notify = func(kind string, d Item) {
		if kind == "steer_queued" && d.Int("queue_id") > 0 {
			requeued = true
		}
		if kind == "tool_start" && !requeued {
			t.Error("image still marked in flight after retiring its socket")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		var req Item
		if err := ws.ReadJSON(&req); err != nil {
			t.Error(err)
			return
		}
		if dials.Add(1) == 1 {
			ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "r1"}})
			a.Queue(Message{Text: "extra instruction", Images: []Item{img}})
			var steer Item
			if err := ws.ReadJSON(&steer); err != nil || steer["type"] != "response.steer" || !strings.Contains(obj.Compact(steer["input"]), img.String("image_url")) {
				t.Error(err, steer)
				return
			}
			ws.WriteJSON(Item{"type": "response.steer.accepted"})
			ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "r1", "status": "completed", "output": []Item{call("c1", "echo tool-result")}}})
			if ws.ReadJSON(&req) == nil {
				t.Error("reused a socket with an unresolved steer")
			}
			return
		}
		input := obj.Compact(req["input"])
		if req["previous_response_id"] != nil || strings.Count(input, "extra instruction") != 1 || strings.Count(input, img.String("image_url")) != 1 || !strings.Contains(input, "function_call_output") {
			t.Error(req["previous_response_id"], input)
		}
		ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "r2", "status": "completed", "output": []Item{say("ok")}}})
	}))
	defer srv.Close()
	defer a.Client.Close()
	a.Config.Steering, a.Config.Base = true, srv.URL
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "run a tool")
	if !requeued || len(a.TakePending()) != 0 || strings.Count(obj.Compact(a.Items()), "extra instruction") != 1 || dials.Load() != 2 {
		t.Fatal(dials.Load(), a.Items())
	}
}

func TestSocketRetryKeepsUnacknowledgedSteerFirst(t *testing.T) {
	a, _ := conversation(t, Item{"stream_max_retries": 1})
	img := Item{"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo="}
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		var req, steer Item
		if err := ws.ReadJSON(&req); err != nil || req["type"] != "response.create" {
			t.Error(err, req)
			return
		}
		if dials.Add(1) == 1 {
			a.Queue(Message{Text: "first", Images: []Item{img}})
			ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "original"}})
			if err := ws.ReadJSON(&steer); err != nil || !strings.Contains(obj.Compact(steer["input"]), img.String("image_url")) {
				t.Error(err, steer)
			}
			return // Disconnect before acknowledging the image.
		}
		ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "retry"}})
		if a.Queue(Message{Text: "second"}).Forwarded {
			if err := ws.ReadJSON(&steer); err != nil {
				t.Error(err)
				return
			}
			ws.WriteJSON(Item{"type": "response.steer.accepted"})
			ws.WriteJSON(Item{"type": "response.completed", "response": Item{"status": "completed"}})
			ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "successor"}})
		}
		ws.WriteJSON(Item{"type": "response.completed", "response": Item{"status": "completed", "output": []Item{say("ok")}}})
	}))
	defer srv.Close()
	defer a.Client.Close()
	a.Config.Steering, a.Config.Base = true, srv.URL
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "start")
	pending := a.TakePending()
	if len(pending) != 2 || pending[0].Text != "first" || pending[1].Text != "second" || pending[0].Forwarded || pending[1].Forwarded {
		t.Fatalf("prompts %q, pending %+v", a.Session.Prompts(), pending)
	}
}
