package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestSubagentForkReplaysOnlyAcceptedInput(t *testing.T) {
	a, req := conversation(t, nil,
		[]Item{call("old", "echo cached-result")},
		[]Item{call("same-batch", "echo late-result"), agentCall("spawn_agent", "spawn", Item{"task": "delegated job", "context": "fork"}), agentCall("wait_agent", "wait", Item{})},
		[]Item{say("report from fork")}, []Item{say("integrated")})
	image := model.DataURL([]byte("\x89PNG\r\n\x1a\nexample"))
	turn := Turn{Message: Message{Text: "parent requirement", Images: []Item{{"type": "input_image", "image_url": image}}}, InitialContext: func() (string, error) { return "initial instructions\n", nil }}
	if out := a.RunTurn(t.Context(), turn); !out.OK() || out.Summary != "integrated" {
		t.Fatal(out)
	}
	if len(*req) != 4 {
		t.Fatalf("unexpected calls: %d", len(*req))
	}
	prefix := (*req)[1].Objects("input")
	child := (*req)[2].Objects("input")
	if len(child) != len(prefix)+1 || obj.Compact(prefix) != obj.Compact(child[:len(prefix)]) || len(model.Open(child)) != 0 {
		t.Fatal("wrong fork boundary", child)
	}
	wire := obj.Compact(child)
	for _, s := range []string{"initial instructions", "parent requirement", "delegated job", image, "cached-result"} {
		if !strings.Contains(wire, s) {
			t.Fatalf("missing %q in %s", s, wire)
		}
	}
	if strings.Count(wire, "initial instructions") != 1 || strings.Contains(wire, "late-result") || strings.Contains(wire, "spawn_agent") {
		t.Fatal(wire)
	}
	var spawned Item
	for _, it := range (*req)[3].Objects("input") {
		if model.AnswerID(it) == "spawn" {
			if err := json.Unmarshal([]byte(it.String("output")), &spawned); err != nil {
				t.Fatal(err)
			}
		}
	}
	if spawned["context"] != "fork" || (*req)[2]["prompt_cache_key"] != (*req)[1]["prompt_cache_key"] {
		t.Fatal(spawned)
	}
	s, err := session.Open(spawned.String("session"))
	if err != nil {
		t.Fatal(err)
	}
	if s.State.Calls != 1 || s.State.Tools != 0 || s.State.Turn != 1 || a.Session.State.Calls != 4 {
		t.Fatal(s.State, a.Session.State)
	}
	if err := os.RemoveAll(a.Session.File("image-blobs")); err != nil {
		t.Fatal(err)
	}
	clone, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(obj.Compact(clone.request().Body(false, false)["input"]), image) {
		t.Fatal("child depends on parent's image blobs")
	}
	if strings.Contains(files.Text(a.Session.File(session.TranscriptFile)), "You are a subagent") {
		t.Fatal("child input leaked into parent")
	}
}

func TestSubagentForkChatAndSteeredInput(t *testing.T) {
	a, _ := conversation(t, nil)
	c := a.Config
	c.Provider = config.Chat
	a.Config = c
	a.items = []Item{model.Note(c.Provider, "parent"), {"role": "assistant", "reasoning_content": "previous-model-only", "content": "first answer"}, model.User(c.Provider, []Item{model.Input("steered")}), {"role": "assistant", "tool_calls": []Item{{"id": "open", "function": Item{"name": "spawn_agent"}}}}}
	a.Session.State.Count = 2
	c.Model = "other-model"
	s, err := a.Session.CreateChild(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.forkChild(s, c); err != nil {
		t.Fatal(err)
	}
	fork, err := New(s, c)
	if err != nil {
		t.Fatal(err)
	}
	a.items[0]["content"] = "mutated"
	if len(fork.items) != 3 || fork.items[0]["content"] != "parent" || fork.items[2]["content"] != "steered" || fork.items[1]["reasoning_content"] != nil || len(model.Open(fork.items)) > 0 {
		t.Fatal(fork.items)
	}
}

func TestInvalidForkDoesNotRunFresh(t *testing.T) {
	a, req := conversation(t, nil, []Item{agentCall("spawn_agent", "invalid", Item{"task": "job", "context": "auto"}), agentCall("spawn_agent", "broken", Item{"task": "job", "context": "fork"})}, []Item{say("ok")})
	img := Item{"type": "input_image", "image_url": "gohand-image:" + strings.Repeat("a", 64)}
	if out := a.Submit(t.Context(), Message{Text: "attachment", Images: []Item{img}}, false); !out.OK() {
		t.Fatal(out)
	}
	folders, _ := filepath.Glob(a.Session.File("agents/*"))
	if len(*req) != 2 || len(folders) > 0 || !strings.Contains(obj.Compact((*req)[1]), "copying fork attachments") {
		t.Fatal(len(*req), folders)
	}
}
