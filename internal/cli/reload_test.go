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

func TestReloadKeepsSessionChoices(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	defer u.closeAgent()
	u.opts.settings["model_options"] = Item{"openai:*": Item{"service_tier": "fast"}}
	u.open(session.Session{}, false, true)
	u.submit("/speed standard")
	u.finishLevelSave()
	saved, err := u.s.Config()
	if err != nil {
		t.Fatal(err)
	}
	u.opts.flags = Item{"model": config.PersistentModel}
	u.open(u.s, false, true)
	if err := u.reloadSession(); err != nil {
		t.Fatal(err)
	}
	after, err := u.s.Config()
	if err != nil || after.Model != saved.Model || u.c.Model != config.PersistentModel || after.Window != saved.Window {
		t.Fatal("reload lost session or resume choices", err, after.Model, saved.Model, u.c.Model, u.c.Window, u.flash)
	}
	u.submit("/model " + saved.Model)
	if u.c.Model != saved.Model || u.c.Speed() != "standard" {
		t.Fatal("lost speed choice", u.c.Speed(), u.flash)
	}
	u.opts.flags = Item{"window": "120000"}
	u.open(u.s, false, true)
	if err := u.reloadSession(); err != nil || u.c.Window != 120000 {
		t.Fatal("lost window", err, u.c.Window)
	}
}

func TestReloadRejectsWalletChange(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	u := sessionApp(t, config.OpenAI)
	defer u.closeAgent()
	setAutoWallet(t, u, "OPENAI_API_KEY")
	seedWalletPlan(t, true)
	if err := u.reloadSession(); err == nil || !strings.Contains(err.Error(), "login changed") {
		t.Fatal("expected login change error", err)
	}
}

func TestReloadChecksNewPromptFits(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	defer u.closeAgent()
	u.submit("/window 30000")
	path := config.Path("SYSTEM.md")
	if err := files.Write(path, []byte(strings.Repeat("a", 150000))); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(Item{"system_prompt_path": path}); err != nil {
		t.Fatal(err)
	}
	if err := u.reloadSession(); err == nil || !strings.Contains(err.Error(), "won't fit") {
		t.Fatal("expected window error", err, u.c.Window)
	}
}
