package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func nextShellEvent(t *testing.T, u *app) event {
	t.Helper()
	select {
	case ev := <-u.events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("worker timed out")
		return event{}
	}
}

func TestSharedShellResultIsNotAPrompt(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	// Keep the foreground shell busy until the other shell has reported its result.
	u.userShell("!!printf private")
	foreground := nextShellEvent(t, u)
	u.userShell("!printf 'shared-%s' 'result'")
	nextShellEvent(t, u).done()
	foreground.done()
	if u.busy() {
		u.cancel()
		for u.busy() {
			if ev := nextShellEvent(t, u); ev.done != nil {
				ev.done()
			}
		}
		t.Fatal("shell output alone started a model turn")
	}
	if len(u.s.Prompts()) != 0 || !u.a.First() || u.editor.Text != "" {
		t.Fatalf("shell output appeared as a prompt: %q, draft %q", u.s.Prompts(), u.editor.Text)
	}
	if raw := files.Text(u.s.File("transcript.json")); strings.Count(raw, "shared-result") != 1 || strings.Contains(raw, "private") {
		t.Fatal("wrong shared context", raw)
	}
	if raw := files.Text(u.s.File(session.HistoryFile)); strings.Count(raw, `"type":"shell"`) != 1 {
		t.Fatal("expected one shell history entry", raw)
	}
}

func TestShellAndPromptSettleSeparately(t *testing.T) {
	for _, mode := range []string{"send", "stop", "retract"} {
		t.Run(mode, func(t *testing.T) {
			requests := make(chan Item, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req Item
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				requests <- req
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "ok"}}}}})
			}))
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			u.userShell("!!printf private")
			foreground := nextShellEvent(t, u)
			u.submit("real question")
			u.userShell("!printf 'shared-%s' 'result'")
			nextShellEvent(t, u).done()
			switch mode {
			case "stop":
				u.key(termui.Esc)
			case "retract":
				u.key(termui.Up)
			}
			foreground.done()
			for u.busy() {
				ev := nextShellEvent(t, u)
				if ev.done != nil {
					ev.done()
				} else {
					u.observe(ev.kind, ev.data)
				}
			}
			prompts := u.s.Prompts()
			if mode == "send" {
				if len(prompts) != 1 || prompts[0] != "real question" || len(requests) != 1 {
					t.Fatalf("wrong submitted questions: %q, requests %d", prompts, len(requests))
				}
				input, err := json.Marshal((<-requests)["input"])
				if err != nil || strings.Count(string(input), "shared-result") != 1 || strings.Contains(string(input), "private") {
					t.Fatalf("wrong model input: %s (%v)", input, err)
				}
			} else if len(prompts) != 0 || len(requests) != 0 || u.editor.Text != "real question" {
				t.Fatalf("wrong unsent input: %q, draft %q, requests %d", prompts, u.editor.Text, len(requests))
			}
			if raw := files.Text(u.s.File("transcript.json")); strings.Count(raw, "shared-result") != 1 {
				t.Fatalf("missing or duplicated shared output: %q", raw)
			}
		})
	}
}

func TestFollowUpPreservesSharedShellOrder(t *testing.T) {
	u, requests := uploadSession(t)
	u.submit("!!printf private")
	foreground := nextShellEvent(t, u)
	share := func(label string) {
		t.Helper()
		u.submit("!printf 'shared-%s' " + label)
		nextShellEvent(t, u).done()
	}
	share("before")
	u.submit("first question")
	share("between")
	u.submit("second question")
	share("after")
	foreground.done()
	finishImageTurn(t, u)

	if len(requests) != 1 {
		t.Fatalf("got %d requests, want one follow-up", len(requests))
	}
	inputs := (<-requests).Objects("input")
	want := []string{"shared-before", "first question", "shared-between", "second question", "shared-after"}
	if len(inputs) != len(want) {
		t.Fatalf("got %d inputs, want %d", len(inputs), len(want))
	}
	for i, label := range want {
		if got := model.Text(inputs[i]["content"]); !strings.Contains(got, label) {
			t.Errorf("input %d: want %q, got %q", i, label, got)
		}
	}
}
