package model

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
)

// One operation is a 20-call chain starting with 256 KiB of history. Measure
// the actual bytes of response.create frames, excluding handshake and framing.
// This includes local transport time, not OpenAI generation or tool execution.
func BenchmarkSocketToolLoop(b *testing.B) {
	var sent, connections atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			b.Error(err)
			return
		}
		defer ws.Close()
		connections.Add(1)
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			sent.Add(int64(len(data)))
			if err := ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "response", "status": "completed", "output": []Item{{"type": "function_call", "call_id": "call", "name": "bash", "arguments": "{}"}}}}); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	c := config.Config{Base: srv.URL, Auth: "none", Model: config.DefaultModel, Provider: config.Responses, KeepReasoning: true, Steering: true}
	first := User(config.Responses, []Item{Input(strings.Repeat("history ", 32<<10))})
	r := Request{Config: c, ID: "bench", Prompt: "test", Tools: Tools("test"), Steerable: true}
	for b.Loop() {
		cl := NewClient()
		r.Items = []Item{first}
		for range 20 {
			result, err := cl.Do(b.Context(), r)
			if err != nil {
				b.Fatal(err)
			}
			r.Items = append(r.Items, result.Items...)
			r.Items = append(r.Items, ToolResult(config.Responses, "call", "ok"))
		}
		cl.Close()
	}
	b.ReportMetric(float64(sent.Load())/float64(b.N), "sent-B/op")
	b.ReportMetric(float64(connections.Load())/float64(b.N), "dials/op")
}
