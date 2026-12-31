package acp

import (
	"testing"

	"gohand/internal/config"
)

func TestEditorSpeedOverrideStaysLiveOnly(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct{ base, speed, tier string }{
		{"priority", "standard", "default"},
		{"default", "fast", "fast"},
		{"default", "ultrafast", "ultrafast"},
		{"priority", "", "priority"},
	} {
		if err := config.Save(item{"auth": "api_key", "service_tier": tc.base}); err != nil {
			t.Fatal(err)
		}
		s := &server{ctx: t.Context(), ready: true, send: func(item) {}, sessions: map[string]*conversation{}, flags: item{"speed": tc.speed}}
		t.Cleanup(func() {
			for _, c := range s.sessions {
				c.close()
			}
		})
		p := item{"cwd": t.TempDir(), "mcpServers": []any{}}
		for _, method := range []string{"session/new", "session/load"} {
			r := s.dispatch(method, 1, p)
			if method == "session/new" {
				p["sessionId"] = r.Get("result").String("sessionId")
			}
			c := s.sessions[p.String("sessionId")]
			if r.Get("error") != nil || c == nil {
				t.Fatal(method, r)
			}
			if got := c.agent.Config.Tier; got != tc.tier {
				t.Errorf("%s speed=%q: live tier=%q, want %q", method, tc.speed, got, tc.tier)
			}
			saved, err := c.agent.Session.Config()
			view := c.agent.Config.SaveView()
			if err != nil || saved.Tier != tc.base || view.Tier != tc.base {
				t.Fatalf("%s speed=%q: saved=%q snapshot=%q, want %q; err=%v", method, tc.speed, saved.Tier, view.Tier, tc.base, err)
			}
		}
	}
}
