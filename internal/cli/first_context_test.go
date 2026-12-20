package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestFirstContextAfterAnotherWriter(t *testing.T) {
	for _, kind := range []string{"terminal", "headless-rewind", "shared-rewind"} {
		t.Run(kind, func(t *testing.T) {
			requests := make(chan Item, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request Item
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				requests <- request
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "reply"}}}}})
			}))
			defer server.Close()
			u := sessionApp(t, server.URL)
			const marker = "unique project instructions"
			if err := files.Write(config.Path("AGENTS.md"), []byte(marker)); err != nil {
				t.Fatal(err)
			}
			other, err := agent.New(u.s, u.c)
			if err != nil {
				t.Fatal(err)
			}
			other.Terminal = true
			if kind == "shared-rewind" {
				if err := other.AddContext("Earlier shell output"); err != nil {
					t.Fatal(err)
				}
			}
			initial, err := firstContext(u.c)
			if err != nil {
				t.Fatal(err)
			}
			if result := other.Submit(t.Context(), agent.Message{Text: initial + "first"}, false); !result.OK() {
				t.Fatal(result)
			}
			<-requests
			switch kind {
			case "terminal", "shared-rewind":
				if kind == "shared-rewind" {
					if err := other.Rewind(0); err != nil {
						t.Fatal(err)
					}
					u.a, u.s = other, other.Session
				}
				u.startTurn(agent.Message{Text: "second"})
				for u.busy() {
					select {
					case e := <-u.events:
						if e.done != nil {
							e.done()
						} else {
							u.observe(e.kind, e.data)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("timeout")
					}
				}
			case "headless-rewind":
				if err := other.Rewind(0); err != nil {
					t.Fatal(err)
				}
				if rc := headless(t.Context(), options{print: true, id: u.s.ID, task: "second", dir: u.c.Dir}); rc != 0 {
					t.Fatal(rc)
				}
			}
			got := obj.Compact((<-requests)["input"])
			if n := strings.Count(got, marker); n != 1 {
				t.Errorf("got %d copies of first-turn instructions, want 1", n)
			}
			prompts := u.s.Prompts()
			if last := prompts[len(prompts)-1]; last != "second" {
				t.Fatalf("context leaked to prompt history: %d bytes, want 6", len(last))
			}
		})
	}
}
