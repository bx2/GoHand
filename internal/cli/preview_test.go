package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/gorilla/websocket"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestPreviewRows(t *testing.T) {
	u := screenApp(t)
	u.expanded = true
	u.cancel = func() {}
	u.started = time.Now()
	u.observe("model_call", nil)
	u.observe("tool_preview", Item{"name": "bash"})
	if got := visibleLines(u.progress(u.started)); !strings.Contains(got, "Preparing command…") || strings.Contains(got, "Running") {
		t.Fatal(got)
	}
	preview := Item{"name": "parallel", "descriptions": []string{"First command", "Read\n\x1b[31mfiles\x1b[0m\t now", "Check tests", strings.Repeat("東京", 50)}}
	u.queued = []queuedMessage{{Draft: "keep this draft"}}
	u.observe("tool_preview", preview)
	rows := u.progress(u.started)
	got := visibleLines(rows)
	if len(rows) != 5 || !strings.Contains(got, "Preparing parallel commands…") || strings.Contains(got, "First command") || !strings.Contains(got, "2. Read files now") || !strings.Contains(got, "4. 東京") || !strings.Contains(got, "keep this draft") || strings.Contains(strings.Join(rows, ""), "\x1b[31m") {
		t.Fatal(got)
	}
	if len(u.log) != 0 || u.running != "" || u.live != "" || u.streamed != 0 {
		t.Fatal("preview changed the timeline, running command, or text counters")
	}
	for _, w := range []int{8, 20, 48, 100} {
		u.screen.Width = w
		for _, row := range u.progress(u.started)[1:4] {
			if ansi.StringWidth(row) > w {
				t.Errorf("width %d: %q", w, row)
			}
		}
	}
	u.screen.Width = 80
	u.screen.Height = 8
	if got := visibleLines(u.progress(u.started)); strings.Contains(got, "東京") || !strings.Contains(got, "keep this draft") {
		t.Fatal(got)
	}
	u.screen.Height = 30
	for _, kind := range []string{"model_call", "text", "reasoning", "retry", "transport_fallback", "usage", "compaction_start"} {
		u.observe("tool_preview", preview)
		u.observe(kind, Item{"delta": "changed", "reason": "test"})
		if u.preview != nil {
			t.Errorf("preview survived %s", kind)
		}
	}
	u.observe("tool_preview", preview)
	u.interrupt()
	if got := visibleLines(u.progress(u.started)); !strings.Contains(got, "Stopping") || strings.Contains(got, "Read files") {
		t.Fatal(got)
	}
}

// Stop the server mid-string until the real foreground worker has delivered
// the preview to the UI. Neither the draft nor arguments.done is executable.
func TestWebSocketPreview(t *testing.T) {
	for _, action := range []string{"finish", "cancel"} {
		t.Run(action, func(t *testing.T) {
			proceed := make(chan struct{}, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				ws.SetReadDeadline(time.Now().Add(6 * time.Second))
				var req Item
				if err := ws.ReadJSON(&req); err != nil {
					t.Error(err)
					return
				}
				call := Item{"type": "function_call", "id": "fc", "call_id": "c1", "name": "bash", "arguments": ""}
				ws.WriteJSON(Item{"type": "response.output_item.added", "item": call, "output_index": 0})
				ws.WriteJSON(Item{"type": "response.function_call_arguments.delta", "item_id": "fc", "output_index": 0, "delta": `{"command":"echo never > forbidden","description":"Draft only`})
				select {
				case <-proceed:
				case <-time.After(5 * time.Second):
					return
				}
				if action == "cancel" {
					return
				}
				args := obj.Compact(Item{"command": "echo once >> count", "description": "Record one line"})
				ws.WriteJSON(Item{"type": "response.function_call_arguments.done", "arguments": args, "item_id": "fc", "output_index": 0})
				ws.WriteJSON(Item{"type": "response.output_item.done", "item": call.With(Item{"arguments": args}), "output_index": 0})
				select {
				case <-proceed:
				case <-time.After(5 * time.Second):
					return
				}
				ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "reply-1", "status": "completed"}})
				var next Item
				if err := ws.ReadJSON(&next); err != nil || next["previous_response_id"] != "reply-1" || !strings.Contains(obj.Compact(next["input"]), "function_call_output") {
					t.Error(err, next)
					return
				}
				ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "reply-2", "status": "completed", "output": []Item{model.Assistant(config.Responses, "All done")}}})
			}))
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			u.expanded = true
			u.screen.Width, u.screen.Height = 90, 26
			u.c.Steering = true
			if err := u.a.Update(u.c); err != nil {
				t.Fatal(err)
			}
			defer u.a.Client.Close()
			u.startTurn(agent.Message{Text: "test preview"})
			defer u.interrupt()
			var stages []string
			deadline := time.After(8 * time.Second)
			for u.busy() {
				select {
				case <-deadline:
					t.Fatalf("timeout waiting for preview: %v", stages)
				case ev := <-u.events:
					if ev.done != nil {
						ev.done()
						continue
					}
					u.observe(ev.kind, ev.data)
					switch ev.kind {
					case "tool_preview":
						rows, _, _ := u.frame()
						got := visibleLines(rows)
						if strings.Contains(got, "forbidden") || !strings.Contains(got, "Preparing command…") || files.Exists(u.c.Dir+"/count") {
							t.Fatal(got)
						}
						if strings.Contains(got, "Draft only") {
							stages = append(stages, "draft")
							if action == "cancel" {
								u.interrupt()
							}
							proceed <- struct{}{}
						} else if strings.Contains(got, "Record one line") {
							stages = append(stages, "ready")
							proceed <- struct{}{}
						}
					case "tool_start":
						stages = append(stages, "running")
						if u.preview != nil || u.activity != "Running" || u.running != "echo once >> count" {
							t.Fatal(u.activity, u.running)
						}
					}
				}
			}
			want := "draft,ready,running"
			if action == "cancel" {
				want = "draft"
			} else if files.Text(u.c.Dir+"/count") != "once\n" {
				t.Fatal("final command was not run exactly once")
			}
			if strings.Join(stages, ",") != want || u.preview != nil || files.Exists(u.c.Dir+"/forbidden") {
				t.Fatal(stages, u.preview)
			}
			if action == "cancel" && files.Exists(u.c.Dir+"/count") {
				t.Fatal("command ran after cancellation")
			}
			for _, body := range []string{files.Text(u.s.File(session.HistoryFile)), files.Text(u.s.File(session.TranscriptFile)), visibleLines(u.conversation())} {
				if strings.Contains(body, "Draft only") || strings.Contains(body, "tool_preview") || strings.Contains(body, "forbidden") {
					t.Fatal("draft leaked into transcript or history")
				}
			}
		})
	}
}
