package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/model"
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
	shared := a.QueueShell(exampleShell)
	a.Queue(Message{Text: "question two"})
	if _, ok := a.Unqueue(shared.ID); ok {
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
	last := a.Session.State.LastResponse
	if a.Session.State.Calls != 2 || last.FirstTextMS == 0 || last.FirstTextMS != last.DurationMS || last.Attempts != 1 {
		t.Fatal(a.Session.State)
	}
}

func TestImageQueuedDuringTool(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("c1", "printf tool-result")}, []Item{say("ok")})
	image := Item{"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo=", "detail": "auto"}
	a.Notify = func(kind string, d Item) {
		if kind == "tool_start" {
			if a.Queue(Message{Text: "[Image #1]", Images: []Item{image}}).Forwarded {
				t.Error("forwarded to a completed request")
			}
			a.Queue(Message{Text: "use this instead"})
		}
	}
	submit(t, a, "run a tool")
	if len(*requests) != 2 || len(a.TakePending()) != 0 {
		t.Fatal("wrong request count or pending input")
	}
	items := (*requests)[1].Objects("input")
	tool := slices.IndexFunc(items, func(m Item) bool { return m["type"] == "function_call_output" })
	if tool < 0 {
		t.Fatal("tool result not returned")
	}
	var users []Item
	for _, m := range items[tool+1:] {
		if m["role"] == "user" {
			users = append(users, m)
		}
	}
	if len(users) != 2 || model.Text(users[0]["content"]) != "[Image #1]" || model.Text(users[1]["content"]) != "use this instead" {
		t.Fatal("incorrect order of messages after tool result")
	}
	parts := users[0].Objects("content")
	if len(parts) != 2 || parts[1]["image_url"] != image["image_url"] || strings.Count(obj.Compact(items), image.String("image_url")) != 1 {
		t.Fatal("queued image missing or duplicated")
	}
}

func TestInterruptWhileApplyingSettings(t *testing.T) {
	a, requests := conversation(t, nil, []Item{call("c1", "printf done")})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.Notify = func(kind string, d Item) {
		switch kind {
		case "tool_start":
			a.QueueSettings(a.Config, Settings{Model: a.Config.Model, Speed: "fast"})
			a.Queue(Message{Text: "unsent"})
		case "settings":
			cancel()
		case "delivered":
			t.Error("delivered a queued message after cancellation")
		}
	}
	out := a.Submit(ctx, Message{Text: "first"}, false)
	pending := a.TakePending()
	if out.Status != "interrupted" || len(*requests) != 1 || a.Config.Speed() != "fast" || len(pending) != 1 || pending[0].Text != "unsent" {
		t.Fatal(out.Status, len(*requests), a.Config.Speed(), pending)
	}
}
