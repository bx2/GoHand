package config

import (
	"reflect"
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestWildcardOverrides(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const settings = `{
      "defaults":{"provider":"openrouter", "model":"anthropic/claude-test:beta"},
      "api":{"extra_params":{"provider":{"allow_fallbacks":false}}},
      "models":{"overrides":{
        "*":{"max_output_tokens":1},
        "openrouter:*":{"max_output_tokens":2,"resend_reasoning":false,"extra_params":{"provider":{"sort":"price"}}},
        "anthropic/*":{"max_output_tokens":3,"max_image_bytes":300,"context_presets":[100,200]},
        "openrouter:anthropic/*":{"max_image_bytes":400,"extra_params":{"cache_control":{"type":"ephemeral"},"provider":{"only":["a","b"]}}},
        "openrouter:anthropic/claude-*":{"max_output_tokens":4},
        "anthropic/claude-test:beta":{"max_output_tokens":5,"resend_reasoning":true},
        "openrouter:anthropic/claude-test:beta":{"max_output_tokens":6,"extra_params":{"provider":{"only":["b"]}}},
        "openai:*":{"max_output_tokens":7}, "codex:*":{"max_output_tokens":8}
      }}
    }`
	if err := files.Write(Path("config.json"), []byte(settings)); err != nil {
		t.Fatal(err)
	}
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(t.TempDir(), true, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	exact := c.Model
	if c.MaxOutput != 6 || c.ImageLimit != 400 || c.SendReasoning != true || len(c.Windows()) != 2 {
		t.Fatal(c.Options())
	}
	want := obj.Object{"allow_fallbacks": false, "sort": "price", "only": []any{"b"}}
	if !reflect.DeepEqual(c.Extra.Get("provider"), want) || c.Extra.Get("cache_control")["type"] != "ephemeral" {
		t.Fatal(c.Extra)
	}
	if err := c.SetModel("anthropic/claude-other"); err != nil || c.MaxOutput != 4 || c.SendReasoning != false || !reflect.DeepEqual(c.Extra.Get("provider")["only"], []any{"a", "b"}) {
		t.Fatal(c.Options(), err)
	}
	if err := c.SetModel("anthropic/other"); err != nil || c.MaxOutput != 3 {
		t.Fatal(c.Options(), err)
	}
	if err := c.SetModel("other/claude-test"); err != nil || c.MaxOutput != 2 || c.Extra["cache_control"] != nil || c.ImageLimit == 400 || len(c.Windows()) != 0 {
		t.Fatal(c.Options(), c.Extra, err)
	}
	if err := c.SetModel(exact); err != nil || !reflect.DeepEqual(c.Extra.Get("provider"), want) {
		t.Fatal(c.Extra, err)
	}
	if err := Save(nil); err != nil {
		t.Fatal(err)
	}
	after, err := Load()
	if err != nil || !reflect.DeepEqual(s, after) {
		t.Fatal(after, err)
	}
	for auth, n := range map[string]int{"chatgpt": 8, "api_key": 7} {
		a, err := New(c.Dir, true, s, obj.Object{"provider": "openai", "auth": auth, "model": exact})
		if err != nil || a.MaxOutput != n || len(a.Extra) != 0 || a.SendReasoning != nil {
			t.Fatal(auth, a.Options(), err)
		}
	}
}

func TestWildcardSessionChanges(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	settings := obj.Object{"auth": "api_key", "model_options": obj.Object{
		"openai:gpt-6*": obj.Object{"prompt_cache_key": false, "mid_turn_steering": false, "service_tier": "fast", "context_window": 200000},
	}}
	c, err := New(t.TempDir(), true, settings, nil)
	if err != nil || c.Cache || c.Steering != false || c.Speed() != "fast" {
		t.Fatal(c.Options(), err)
	}
	if err := c.SetSpeed("standard"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetWindow("210000"); err != nil {
		t.Fatal(err)
	}
	if err := files.WriteJSON(Path("session.json"), c); err != nil {
		t.Fatal(err)
	}
	c, err = Read(Path("session.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetModel(PersistentModel); err != nil || c.Speed() != "fast" || c.Window != 200000 {
		t.Fatal(c.Options(), err)
	}
	if err := c.SetModel("gpt-5.5"); err != nil || c.Speed() != "standard" || !c.Cache || c.Steering != nil {
		t.Fatal(c.Options(), c.Cache, c.Steering, err)
	}
	if err := c.SetModel(DefaultModel); err != nil || c.Speed() != "standard" || c.Window != 210000 || c.Cache {
		t.Fatal(c.Options(), err)
	}
}

func TestRejectInvalidWildcards(t *testing.T) {
	for _, key := range []string{"openrouter:*/model", "openrouter:**"} {
		if err := flattenSettings(obj.Object{"model_options": obj.Object{key: obj.Object{}}}); err == nil {
			t.Errorf("accepted %s", key)
		}
	}
}
