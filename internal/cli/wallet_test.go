package cli

import (
	"testing"

	"gohand/internal/config"
	"gohand/internal/files"
)

func TestModelPicksTheWallet(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "unit-test-key")
	model := config.PersistentModel

	// Auto resolves to the plan when both credentials exist.
	first := t.TempDir()
	t.Setenv("GOHAND_HOME", first)
	files.WriteJSON(config.Path("auth.json"), Item{
		"active":   "acct",
		"accounts": Item{"acct": Item{"subject": "s", "email": "me@example.com", "plan_usage": true, "refresh_token": "r"}},
		"api_keys": Item{},
	})
	settings := Item{"projects": Item{config.ProjectKey(t.TempDir()): "untrusted"}, "session_titles": "off", "model": model}
	if err := config.Save(settings); err != nil {
		t.Fatal(err)
	}
	fresh, err := config.New(t.TempDir(), false, settings, nil)
	if err != nil || fresh.OptionScope != "codex" {
		t.Fatalf("auto should prefer the plan: %q %v", fresh.OptionScope, err)
	}

	// sessionApp installs its own home; seed that one too.
	u := sessionApp(t, config.OpenAI)
	files.WriteJSON(config.Path("auth.json"), Item{
		"active":   "acct",
		"accounts": Item{"acct": Item{"subject": "s", "email": "me@example.com", "plan_usage": true, "refresh_token": "r"}},
		"api_keys": Item{},
	})
	u.submit("/model codex:" + model)
	if u.c.Auth != "chatgpt" || u.c.OptionScope != "codex" || u.c.ProviderAuth["openai"].Auth != "chatgpt" {
		t.Fatalf("codex entry did not pin the plan: %+v %q", u.c, u.flash)
	}
	u.submit("/model openai:" + model)
	if u.c.Auth != "api_key" || u.c.OptionScope != "openai" || u.c.ProviderAuth["openai"].Auth != "api_key" || u.c.ProviderAuth["openai"].KeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("openai entry did not pin credits: %+v %q", u.c, u.flash)
	}
	// Without a key the credits wallet must be refused, keeping the prior pin.
	t.Setenv("OPENAI_API_KEY", "")
	u.submit("/model openai:" + model)
	if u.flash == "" || u.c.Auth != "api_key" {
		t.Fatalf("credits selection should have been refused: %+v %q", u.c, u.flash)
	}
}
