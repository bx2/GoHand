package acp

import (
	"testing"

	"gohand/internal/config"
)

func TestTraceSettingOnEditorReload(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	s := &server{ctx: t.Context(), ready: true, send: func(item) {}, sessions: map[string]*conversation{}, flags: item{"auth": "none", "api_base": "http://127.0.0.1:1"}}
	defer func() {
		for _, c := range s.sessions {
			c.close()
		}
	}()
	p := item{"cwd": t.TempDir(), "mcpServers": []any{}}
	created := s.dispatch("session/new", 1, p)
	id := created.Get("result").String("sessionId")
	if s.sessions[id] == nil || s.sessions[id].agent.Client.Trace != nil {
		t.Fatal("expected new session without request tracing", created)
	}
	p["sessionId"] = id
	for _, enabled := range []bool{true, false} {
		if err := config.Save(item{"trace_requests": enabled}); err != nil {
			t.Fatal(err)
		}
		if result := s.dispatch("session/load", 2, p); result.Get("error") != nil || (s.sessions[id].agent.Client.Trace != nil) != enabled {
			t.Fatalf("expected tracing=%t on reload: %v", enabled, result)
		}
	}
}
