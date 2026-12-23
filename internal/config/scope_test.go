package config

import (
	"gohand/internal/files"
	"gohand/internal/obj"
	"testing"
)

func TestScopedModelOptions(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "default-key")
	t.Setenv("WORK_KEY", "work-key")
	t.Setenv("EMPTY_KEY", "")
	if err := files.WriteJSON(Path("auth.json"), obj.Object{"active": "me", "accounts": obj.Object{"me": obj.Object{"plan_usage": true, "refresh_token": "test"}}}); err != nil {
		t.Fatal(err)
	}
	settings := obj.Object{"model_options": obj.Object{
		DefaultModel:                 obj.Object{"max_output_tokens": 123, "context_window": 111},
		"codex:" + DefaultModel:      obj.Object{"context_window": 222},
		"openai:" + DefaultModel:     obj.Object{"context_window": 333},
		"openrouter:" + DefaultModel: obj.Object{"context_window": 444},
	}}
	for _, tc := range []struct {
		flags          obj.Object
		prefix         string
		window, output int
	}{
		{nil, "codex:", 222, 123},
		{obj.Object{"api_key_env": "WORK_KEY"}, "openai:", 333, 123},
		{obj.Object{"api_key_env": "EMPTY_KEY"}, "codex:", 222, 123},
		{obj.Object{"auth": "api_key"}, "openai:", 333, 123},
		{obj.Object{"auth": "chatgpt"}, "codex:", 222, 123},
		{obj.Object{"provider": "openrouter", "model": DefaultModel}, "openrouter:", 444, 0},
		{obj.Object{"api_base": "https://example.test"}, "", 111, 123},
	} {
		c, err := New(t.TempDir(), true, settings, tc.flags)
		if err != nil || c.OptionKey() != tc.prefix+DefaultModel || c.Window != tc.window || c.MaxOutput != tc.output {
			t.Errorf("%v: %s %d %d %v", tc.flags, c.OptionKey(), c.Window, c.MaxOutput, err)
		}
	}
}

func TestScopedPlanCache(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	if err := files.WriteJSON(Path("models.json"), obj.Object{"plan_fetched": 1, "plan_windows": obj.Object{DefaultModel: 123}, "models": obj.Object{DefaultModel: obj.Object{"context_window": 456}}}); err != nil {
		t.Fatal(err)
	}
	for auth, want := range map[string]int{"chatgpt": 123, "api_key": 456} {
		c, err := New(t.TempDir(), true, obj.Object{"auth": auth}, nil)
		if err != nil || c.Window != want {
			t.Fatal(auth, c.Window, err)
		}
	}
}
