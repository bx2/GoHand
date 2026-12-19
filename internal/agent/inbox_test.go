package agent

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/obj"
)

var exampleShell = ShellOutput{Command: "pwd", Output: "/work/example\n"}

func checkSharedOutput(t *testing.T, a *Agent, prompts ...string) {
	t.Helper()
	if got := a.Session.Prompts(); !slices.Equal(got, prompts) {
		t.Fatalf("got prompts %q, want %q", got, prompts)
	}
	if len(a.TakePending()) != 0 || strings.Count(obj.Compact(a.Items()), "/work/example") != 1 {
		t.Fatal("duplicated or lost shared output")
	}
	var shells int
	for _, e := range a.Session.Visible() {
		if e.String("type") == "shell" && e.String("output") == exampleShell.Output {
			shells++
		}
	}
	if shells != 1 {
		t.Fatalf("got %d shell history entries, want one", shells)
	}
}

func TestSharedOutputAtModelBoundary(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("ok")})
	a.Queue(Message{Text: "question one"})
	a.QueueShell(exampleShell)
	a.Queue(Message{Text: "question two"})
	if a.Unqueue(exampleShell.text()) {
		t.Fatal("retracted a command as typed text")
	}
	submit(t, a, "primary")
	input := obj.Compact((*req)[0]["input"])
	if first, mid, last := strings.Index(input, "question one"), strings.Index(input, "/work/example"), strings.Index(input, "question two"); first < 0 || mid <= first || last <= mid {
		t.Fatal("reordered input", input)
	}
	checkSharedOutput(t, a, "primary", "question one", "question two")
}

func TestSharedOutputDuringSteering(t *testing.T) {
	a, _ := conversation(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		var req Item
		if err := ws.ReadJSON(&req); err != nil || req.String("type") != "response.create" {
			t.Error(req, err)
			return
		}
		send := func(kind string, data Item) {
			if err := ws.WriteJSON(Item{"type": kind, "response": data}); err != nil {
				t.Error(err)
			}
		}
		send("response.created", Item{"id": "r1"})
		a.QueueShell(exampleShell)
		var steer Item
		if err := ws.ReadJSON(&steer); err != nil || steer.String("type") != "response.steer" || steer.String("input") != exampleShell.text() {
			t.Error(steer, err)
			return
		}
		send("response.steer.accepted", nil)
		send("response.completed", Item{"status": "completed"})
		send("response.created", Item{"id": "r2"})
		send("response.completed", Item{"status": "completed", "output": []Item{say("answer")}})
	}))
	defer srv.Close()
	a.Config.Base, a.Config.Steering = srv.URL, true
	if err := a.Session.SaveConfig(a.Config); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "primary")
	checkSharedOutput(t, a, "primary")
}
