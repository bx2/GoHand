package acp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
)

func TestPromptDrainsWorkers(t *testing.T) {
	for _, want := range []string{"end_turn", "cancelled"} {
		t.Run(want, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			started, release := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req item
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				input := req.Objects("input")
				out := item{"type": "message", "role": "assistant", "content": []item{{"type": "output_text", "text": "finished"}}}
				switch {
				case strings.HasSuffix(model.Text(input[0]["content"]), "child"):
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				case len(input) == 1:
					out = item{"type": "function_call", "name": "spawn_agent", "call_id": "spawn", "arguments": `{"task":"child"}`}
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(item{"status": "completed", "output": []item{out}})
			}))
			defer srv.Close()
			replies := make(chan item, 1)
			rootFinished := make(chan struct{}, 1)
			s := &server{ctx: t.Context(), ready: true, sessions: map[string]*conversation{}, flags: item{"auth": "none", "api_base": srv.URL}, send: func(m item) {
				if m["id"] == 2 {
					replies <- m
				}
				if m.Get("params").Get("update").String("sessionUpdate") == "agent_message_chunk" {
					rootFinished <- struct{}{}
				}
			}}
			created := s.dispatch("session/new", 1, item{"cwd": t.TempDir(), "mcpServers": []any{}})
			id := created.Get("result").String("sessionId")
			c := s.sessions[id]
			if c == nil {
				t.Fatal(created)
			}
			defer c.close()
			p := item{"sessionId": id, "prompt": []any{item{"type": "text", "text": "root"}}}
			if result := s.dispatch("session/prompt", 2, p); result != nil {
				t.Fatal(result)
			}
			for _, ready := range []chan struct{}{started, rootFinished} {
				select {
				case <-ready:
				case got := <-replies:
					t.Fatalf("early response: %v", got)
				case <-time.After(5 * time.Second):
					t.Fatal("worker or root did not reach drain")
				}
			}
			select {
			case got := <-replies:
				t.Fatalf("response while worker blocked: %v", got)
			case <-time.After(100 * time.Millisecond):
			}
			if want == "cancelled" {
				s.dispatch("session/cancel", nil, p)
			} else {
				close(release)
			}
			select {
			case got := <-replies:
				if got.Get("result").String("stopReason") != want {
					t.Fatal(got)
				}
				for _, worker := range c.agent.Workers() {
					if worker["status"] == "running" {
						t.Fatal(worker)
					}
				}
			case <-time.After(5 * time.Second):
				t.Fatal("prompt did not finish")
			}
		})
	}
}
