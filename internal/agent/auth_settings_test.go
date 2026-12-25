package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
)

func saveTestPlan(t *testing.T) {
	t.Helper()
	store := auth.Store{Active: "me", Accounts: map[string]*auth.Account{
		"me": {Plan: true, Access: "plan", Refresh: "refresh", Expires: float64(time.Now().Add(time.Hour).Unix())},
	}}
	if err := files.WriteJSON(config.Path("auth.json"), store); err != nil {
		t.Fatal(err)
	}
}

func authSettingsAgent(t *testing.T, settings Item) *Agent {
	t.Helper()
	c, err := config.New(t.TempDir(), true, settings, Item{"mid_turn_steering": false})
	if err != nil {
		t.Fatal(err)
	}
	s, err := CreateSession(c, true)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(s, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.Terminal = true
	return a
}

func TestQueuedSwitchRejectsAutoLogout(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "fallback")
	saveTestPlan(t)
	a := authSettingsAgent(t, nil)
	before := files.Text(a.Session.File("config.json"))
	var result SettingsResult
	a.Notify = func(kind string, d Item) {
		if kind == "settings" {
			result = d["result"].(SettingsResult)
			a.AcknowledgeSettings(result.Err != nil)
		}
	}
	calls := 0
	teamProvider(t, a, func(context.Context, Item, string, map[string]string) []Item {
		calls++
		if calls > 1 {
			return []Item{say("unexpected continuation")}
		}
		p, err := a.QueueSettings(a.Config, Settings{Model: config.PersistentModel, Switch: true})
		if err != nil || p.Preview.OptionScope != "codex" {
			t.Fatal("expected ChatGPT preview", err)
		}
		a.Queue(Message{Text: "only on my plan"})
		if err := os.Remove(config.Path("auth.json")); err != nil {
			t.Fatal(err)
		}
		return []Item{call("c1", "printf done")}
	})
	out := a.Submit(t.Context(), Message{Text: "first"}, false)
	if calls != 1 || out.OK() || result.Err == nil || result.ModelSelected {
		t.Fatal("switch did not stop at logout", calls, out, result.Err)
	}
	if a.Config.OptionScope != "codex" || a.Config.Model != config.DefaultModel || files.Text(a.Session.File("config.json")) != before {
		t.Fatal("logout changed the running or saved selection")
	}
	if q := a.TakePending(); len(q) != 1 || !q[0].Restore || q[0].Text != "only on my plan" {
		t.Fatal("follow-up not held for confirmation", q)
	}
}

func TestUpdateAuthChecksSavedWindowWithTemporaryModel(t *testing.T) {
	for _, mode := range []string{"api_key", "auto"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			t.Setenv("OPENAI_API_KEY", "key")
			a := authSettingsAgent(t, Item{"auth": mode, "context_window": 500000, "model_options": Item{
				"codex:" + config.DefaultModel: Item{"context_window": 272000},
			}})
			if err := a.AddContext(strings.Repeat("x", 271000*4)); err != nil {
				t.Fatal(err)
			}
			if err := a.Config.SetModel(config.PersistentModel); err != nil {
				t.Fatal(err)
			}
			if err := a.ResumeWindow(""); err != nil {
				t.Fatal(err)
			}
			before := files.Text(a.Session.File("config.json"))
			saveTestPlan(t)
			next := a.Config
			next.Auth = "auto"
			if err := a.UpdateAuth(next); err == nil || !strings.Contains(err.Error(), "/compact") {
				t.Fatal("missed the saved model's smaller window", err)
			}
			if !a.TemporaryModel() || a.Config.OptionScope != "openai" || a.Config.Window != 500000 || files.Text(a.Session.File("config.json")) != before {
				t.Fatal("rejected login changed the running or saved selection")
			}
		})
	}
}

func TestResumeWindowPreservesAutomaticWallet(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "key")
	first := authSettingsAgent(t, nil)
	c := first.Config
	if err := c.SetWindow("250000"); err != nil {
		t.Fatal(err)
	}
	if err := c.OverrideSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	resumed, err := New(first.Session, c)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if err := resumed.ResumeWindow("250000"); err != nil {
		t.Fatal(err)
	}
	saved, err := first.Session.Config()
	if err != nil || saved.Window != 250000 || saved.Auth != "auto" || resumed.Config.Auth != "auto" || saved.Speed() != "standard" {
		t.Errorf("window-only resume changed the wallet or saved a temporary tier: %v, %d, %q, %q, %q", err, saved.Window, saved.Auth, resumed.Config.Auth, saved.Speed())
	}
	if err := first.AddContext("from the original terminal"); err != nil {
		t.Error(err)
	}
	saveTestPlan(t)
	if automatic, err := first.Session.Config(); err != nil || automatic.OptionScope != "codex" {
		t.Fatal("window-only resume kept API billing after sign-in", automatic.OptionScope, err)
	}
}

func TestUpdateAuthPreservesSavedLevelsOnSameWallet(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "key")
	a := authSettingsAgent(t, Item{"model_options": Item{
		"openai:" + config.DefaultModel: Item{"context_window": 300000},
		"codex:" + config.DefaultModel:  Item{"context_window": 500000, "reasoning_effort": "high"},
	}})
	if err := a.Config.SetEffort("low"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveLevel(a.Config, "reasoning_effort"); err != nil {
		t.Fatal(err)
	}
	// The running flags should neither replace the saved choice nor be lost.
	if err := a.Config.OverrideEffort("medium"); err != nil {
		t.Fatal(err)
	}
	if err := a.Config.OverrideSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	before := a.Config
	saveTestPlan(t) // auto would now resolve to the new plan
	pinned := before
	pinned.PinWallet() // adding credentials keeps the current payer
	if err := a.UpdateAuth(pinned); err != nil {
		t.Fatal(err)
	}
	if a.Config.Auth != "api_key" || a.Config.Effort != "medium" || a.Config.Speed() != "fast" {
		t.Fatal("lost temporary settings", a.Config.Auth, a.Config.Effort, a.Config.Speed())
	}
	saved, err := a.Session.Config()
	if err != nil || saved.Auth != "api_key" || saved.Effort != "low" || saved.Speed() != "standard" || saved.Window != 300000 {
		t.Fatal("credential change reset saved levels", err, saved.Auth, saved.Effort, saved.Speed(), saved.Window)
	}
}
