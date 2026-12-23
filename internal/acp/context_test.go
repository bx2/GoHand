package acp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/mcp"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestMCPRefreshIsNotUserInput(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if !strings.Contains(obj.Compact(req["input"]), "editor-server") {
			t.Error("refresh not sent to model")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(item{"status": "completed", "output": []item{{"type": "message", "role": "assistant", "content": []item{{"type": "output_text", "text": "ok"}}}}})
	}))
	defer srv.Close()
	cfg, err := config.New(t.TempDir(), true, nil, item{"auth": "none", "api_base": srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	s, err := agent.CreateSession(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Append("user", item{"text": "original"}); err != nil {
		t.Fatal(err)
	}
	s, err = session.Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(s, cfg)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := mcp.Bind(s.Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := conversation{agent: a, broker: broker, s: &server{ctx: t.Context(), send: func(item) {}}, refresh: true, note: "editor-server", cancel: cancel}
	c.turn(ctx, 1, agent.Message{Text: "my actual prompt"})
	if got := strings.Join(s.Prompts(), ","); got != "original,my actual prompt" {
		t.Fatalf("history contains internal instructions: %q", got)
	}
}

func TestEditorBrokerTracksRootAndWorkers(t *testing.T) {
	b, err := mcp.Bind(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	c := conversation{s: &server{ctx: t.Context()}, broker: b}
	c.brokerActivity("root", true)
	c.event("agent_progress", item{"id": "child", "status": "running"})
	c.brokerActivity("root", false)
	c.event("agent_progress", item{"id": "child", "status": "running"})
	if len(c.active) != 1 || !c.active["child"] {
		t.Fatal(c.active)
	}
	c.brokerActivity("root", true)
	c.event("agent_progress", item{"id": "child", "status": "done"})
	if len(c.active) != 1 || !c.active["root"] {
		t.Fatal(c.active)
	}
	c.brokerActivity("root", false)
	if len(c.active) != 0 {
		t.Fatal(c.active)
	}
}
