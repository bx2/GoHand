package cli

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	"gohand/internal/termui"
)

func TestTerminalPrewarm(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		request, cache, trusted, edit bool
	}{
		{"request", true, false, true, false},
		{"cache", false, true, true, false},
		{"both", true, true, false, false},
		{"changed context", true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := make(chan Item, 8)
			var dials atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				dials.Add(1)
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				for {
					var body Item
					if ws.ReadJSON(&body) != nil {
						return
					}
					response := Item{"status": "completed", "output": []Item{}}
					switch {
					case body.Get("prompt_cache_options").Bool("prewarm"):
						response["id"] = "cache-only"
						response["usage"] = Item{"input_tokens": 1500, "input_tokens_details": Item{"cache_write_tokens": 1500}}
					case body["generate"] == false:
						response["id"] = "prepared"
					default:
						response["id"] = "real"
						response["output"] = []Item{model.Assistant(config.Responses, "answer")}
						response["usage"] = Item{"input_tokens": 1800}
					}
					ws.WriteJSON(Item{"type": "response.created", "response": response.Pick("id")})
					ws.WriteJSON(Item{"type": "response.completed", "response": response})
					frames <- body
				}
			}))
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			wantTraces := 0
			if tc.request && tc.cache {
				u.a.EnableTracing()
				wantTraces = 1
			}
			defer u.a.Client.Close()
			defer u.interrupt()
			u.c.Steering, u.c.Project = true, tc.trusted
			if err := u.a.Update(u.c); err != nil {
				t.Fatal(err)
			}
			project := filepath.Join(u.c.Dir, "AGENTS.md")
			if err := files.Write(project, []byte("PROJECT-BEFORE")); err != nil {
				t.Fatal(err)
			}
			u.opts.settings["request_prewarm"] = tc.request
			u.opts.settings["prompt_cache_prewarm"] = tc.cache
			before := files.Text(u.s.File(session.HistoryFile))
			u.images["[Image #1]"] = "ATTACHMENT-BYTES"
			u.handleKeys([]string{termui.Paste + "SECRET-DRAFT [Image #1]"})
			u.handleKeys([]string{"z"})
			next := func() Item {
				t.Helper()
				select {
				case body := <-frames:
					raw := obj.Compact(body)
					if strings.Contains(raw, "SECRET-DRAFT") || strings.Contains(raw, "ATTACHMENT-BYTES") || strings.Contains(raw, "[Image #1]") {
						t.Fatal("sent draft or attachment")
					}
					if body["type"] != "response.create" || body.String("instructions") == "" || len(body.Objects("tools")) == 0 || body["store"] != false || body["stream"] != nil || body["prompt_cache_key"] != u.s.CacheID {
						t.Fatal("wrong request settings")
					}
					return body
				case <-time.After(4 * time.Second):
					t.Fatal("missing request")
				}
				return nil
			}
			var prefix string
			if tc.cache {
				body := next()
				input := body.Objects("input")
				if !body.Get("prompt_cache_options").Bool("prewarm") || body["generate"] != nil || len(input) != 1 || input[0]["role"] != "user" {
					t.Fatal("unexpected cache warmup")
				}
				prefix = obj.Compact(input[0])
				if !strings.Contains(prefix, "<environment>") || strings.Contains(prefix, "PROJECT-BEFORE") != tc.trusted {
					t.Fatal("cache prefix ignored trust")
				}
			}
			if tc.request {
				body := next()
				if body["generate"] != false || body["prompt_cache_options"] != nil || obj.Compact(body["input"]) != "[]" || strings.Contains(obj.Compact(body), "PROJECT-BEFORE") {
					t.Fatal("request warmup sent more than instructions and tools")
				}
			}
			if len(u.events) != 0 || u.busy() || u.a.Client.Steering.Active() || files.Text(u.s.File(session.HistoryFile)) != before {
				t.Fatal("warmup started a turn or recorded history")
			}
			if tc.edit {
				if err := files.Write(project, []byte("PROJECT-AFTER")); err != nil {
					t.Fatal(err)
				}
			}
			u.handleKeys([]string{"\x15", termui.Paste + "final question", termui.Enter})
			finishImageTurn(t, u)
			body := next()
			var previous any
			if tc.request {
				previous = "prepared"
			}
			if dials.Load() != 1 || len(frames) != 0 || body["previous_response_id"] != previous || body["generate"] != nil || body["prompt_cache_options"] != nil {
				t.Fatal("wrong generated turn", dials.Load(), body["previous_response_id"])
			}
			input := body.Objects("input")
			if !strings.HasSuffix(model.Text(input[len(input)-1]["content"]), "final question") {
				t.Fatal("missing final edit")
			}
			if tc.cache {
				if len(input) != 2 || (!tc.edit && obj.Compact(input[0]) != prefix) || tc.edit && !strings.Contains(obj.Compact(input[0]), "PROJECT-AFTER") {
					t.Fatal("context was stale or did not match")
				}
				if u.s.State.Written != 1500 || u.s.State.Input != 3300 || u.s.State.Context != 1800 {
					t.Fatal("incorrect cache accounting", u.s.State)
				}
			} else if u.s.State.Calls != 1 || !strings.Contains(obj.Compact(input), "PROJECT-BEFORE") {
				t.Fatal("missing normal first-turn context")
			}
			if prompts := u.s.Prompts(); len(prompts) != 1 || prompts[0] != "final question" || u.s.State.Turn != 1 {
				t.Fatal("warmup in history", prompts)
			}
			traces := 0
			if _, err := u.s.WalkTrace(func(e session.TraceEntry) {
				traces++
				if !e.Verified() {
					t.Error("invalid trace")
				}
			}); err != nil || traces != wantTraces {
				t.Fatal("warmup in trace", traces, err)
			}
		})
	}
}
