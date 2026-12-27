package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestReloadSession(t *testing.T) {
	requests := make(chan Item, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body Item
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		requests <- body
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "reply-before"}}}}})
	}))
	defer server.Close()
	u := sessionApp(t, server.URL)
	defer u.closeAgent()
	id := u.s.ID
	turn := func(text string) Item {
		if out := u.a.RunTurn(t.Context(), cliTurn(u.c, agent.Message{Text: text})); !out.OK() {
			t.Fatal(out)
		}
		return <-requests
	}
	turn("question-before")
	path := config.Path("SYSTEM.md")
	skill := filepath.Join(os.Getenv("HOME"), ".agents", "skills", "fresh-skill", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{path: "new-system-text", skill: "new-skill-description", config.Path("AGENTS.md"): "new-agent-text", filepath.Join(u.c.Dir, "AGENTS.md"): "not-trusted-text"} {
		if err := files.Write(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.Save(Item{"system_prompt_path": path, "bash_timeout_s": 47, "editor_mode": "vim", "mcp_servers": Item{"fresh-server": Item{"command": "unused"}}, "api_base": "https://example.invalid", "model": "wrong-model"}); err != nil {
		t.Fatal(err)
	}
	if !u.slash("/reload", "") || u.s.ID != id || u.c.BashTimeout != 47 || !u.editor.Vim || u.c.Base != server.URL || !slices.ContainsFunc(u.commands, func(c choice) bool { return c.Label == "/skill:fresh-skill" }) {
		t.Fatal("reload failed", u.flash, u.c.BashTimeout)
	}
	body := turn("question-after")
	input := obj.Compact(body["input"])
	if !strings.Contains(body.String("instructions"), "new-system-text") || strings.Contains(input, "not-trusted-text") || body.String("model") == "wrong-model" {
		t.Fatal(body)
	}
	for _, want := range []string{"question-before", "reply-before", "new-agent-text", "fresh-skill", "fresh-server", "question-after"} {
		if strings.Count(input, want) < 1 {
			t.Errorf("missing %q", want)
		}
	}
	saved, err := u.s.Config()
	if err != nil || saved.BashTimeout != 47 || !strings.Contains(files.Text(u.s.File("prompt.md")), "new-system-text") {
		t.Fatal("reload did not persist", err)
	}
}

func TestReloadBeforeFirstAndInvalidSettings(t *testing.T) {
	u := sessionApp(t, "http://localhost:9999")
	defer u.closeAgent()
	if err := u.reloadSession(); err != nil {
		t.Fatal(err)
	}
	if !u.a.First() || files.Exists(u.s.File(session.TranscriptFile)) {
		t.Fatal("reload added a turn")
	}
	old := files.Text(u.s.File("prompt.md"))
	if err := config.Save(Item{"system_prompt_path": config.Path("missing"), "bash_timeout_s": 9}); err != nil {
		t.Fatal(err)
	}
	if err := u.reloadSession(); err == nil || u.c.BashTimeout == 9 || files.Text(u.s.File("prompt.md")) != old {
		t.Fatal("invalid reload changed the session", err)
	}
}
