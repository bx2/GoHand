package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestSteeredUsageSurvivesSuccessorFailure(t *testing.T) {
	for _, end := range []string{"failed", "retried"} {
		t.Run(end, func(t *testing.T) {
			a, _ := conversation(t, Item{"stream_max_retries": 1})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				ws.SetReadDeadline(time.Now().Add(4 * time.Second))
				var req, steer Item
				if err := ws.ReadJSON(&req); err != nil {
					t.Error(err)
					return
				}
				send := func(kind string, data Item) {
					if err := ws.WriteJSON(Item{"type": kind, "response": data}); err != nil {
						t.Error(err)
					}
				}
				if strings.Contains(obj.Compact(req["input"]), "correction") {
					send("response.completed", Item{"status": "completed", "output": []Item{say("answer")}, "usage": Item{"input_tokens": 17, "output_tokens": 2, "cost_usd": 0.02}})
					return
				}
				send("response.created", Item{"id": "parent"})
				a.Queue(Message{Text: "correction"})
				if err := ws.ReadJSON(&steer); err != nil || steer["type"] != "response.steer" {
					t.Error(err, steer)
					return
				}
				send("response.steer.accepted", nil)
				send("response.completed", Item{"status": "completed", "usage": Item{"input_tokens": 101, "output_tokens": 10, "cost_usd": 0.01}})
				send("response.created", Item{"id": "successor"})
				if end == "failed" {
					send("response.failed", Item{"error": Item{"code": "invalid_request_error", "message": "successor unavailable"}})
				}
			}))
			defer srv.Close()
			defer a.Client.Close()
			a.Config.Steering, a.Config.Base = true, srv.URL
			if err := a.Session.SaveConfig(a.Config); err != nil {
				t.Fatal(err)
			}
			var calls []session.ResponseStats
			a.Notify = func(kind string, data Item) {
				if kind == "usage" {
					calls = append(calls, data["last_response"].(session.ResponseStats))
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out := a.Submit(ctx, Message{Text: "start"}, false)
			m := a.Session.State
			if end == "failed" {
				if out.OK() || !strings.Contains(out.Summary, "successor unavailable") || m.Calls != 1 || m.Input != 101 || m.Output != 10 || m.Cost != 0.01 {
					t.Fatal(out, m.Usage)
				}
			} else if !out.OK() || m.Calls != 2 || m.Input != 118 || m.Output != 12 || m.Cost != 0.03 || m.LastResponse.Input != 17 || m.LastResponse.Attempts != 2 {
				t.Fatal(out, m.Usage, m.LastResponse)
			}
			if len(calls) != m.Calls || calls[0].Input != 101 || calls[0].Attempts != 1 || calls[0].DurationMS == 0 {
				t.Fatal(calls)
			}
		})
	}
}
