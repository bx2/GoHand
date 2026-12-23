package config

import (
	"fmt"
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

func TestOverrideEndpointIsolation(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const custom = "https://example.test/v1"
	private := obj.Object{"send_reasoning": true, "request_extra": obj.Object{"user": "personal"}}
	s := obj.Object{"provider": "openrouter", "model_options": obj.Object{"*": private, "openrouter:*": private}}
	c, err := New(t.TempDir(), true, s, obj.Object{"provider": Chat, "api_base": custom, "model": "other"})
	if err != nil || c.SendReasoning != nil || c.Extra["user"] != nil {
		t.Errorf("changed API base: %v %v %v", c.SendReasoning, c.Extra, err)
	}
	s = obj.Object{"provider": Chat, "api_base": custom, "model_options": obj.Object{
		"openrouter:*": private, "codex:*": private, "openai:*": private,
		"vendor/model:*": obj.Object{"max_output_tokens": 123},
	}}
	for _, id := range []string{"openrouter:latest", "codex:latest", "openai:latest", "vendor/model:beta"} {
		c, err := New(t.TempDir(), true, s, obj.Object{"model": id})
		if err != nil || c.SendReasoning != nil || c.Extra["user"] != nil || (id == "vendor/model:beta" && c.MaxOutput != 123) {
			t.Errorf("custom model %q: %v %v", id, c.Options(), err)
		}
	}
	s = obj.Object{"api_base": custom, "model_options": obj.Object{"gpt-*": obj.Object{"service_tier": "fast"}, "openai:*": obj.Object{"max_output_tokens": 345}}}
	c, err = New(t.TempDir(), true, s, obj.Object{"api_base": OpenAI, "auth": "api_key"})
	if err != nil || c.Tier != "" || c.MaxOutput != 345 {
		t.Errorf("changed to OpenAI: %v %v", c.Options(), err)
	}
}

func TestNestedReplacementsAreAppliedInOrder(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	for _, reset := range []any{nil, "throughput", []any{"item"}} {
		c, err := New(t.TempDir(), true, obj.Object{"provider": "openrouter", "request_extra": obj.Object{"provider": obj.Object{"sort": obj.Object{"by": "price", "partition": "none"}, "zdr": true}}, "model_options": obj.Object{
			"openrouter:*":           obj.Object{"request_extra": obj.Object{"provider": obj.Object{"sort": reset}}},
			"openrouter:anthropic/*": obj.Object{"request_extra": obj.Object{"provider": obj.Object{"sort": obj.Object{"by": "latency"}}}},
		}}, nil)
		provider := c.Extra.Get("provider")
		if err != nil || !provider.Bool("zdr") || !reflect.DeepEqual(provider.Get("sort"), obj.Object{"by": "latency"}) {
			t.Errorf("after %v: %v, %v", reset, provider, err)
		}
	}
}

func TestModelSelectionRequiresConcreteID(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	for _, id := range []string{"*", "gpt-*", "vendor/*/latest"} {
		if _, err := New(t.TempDir(), true, nil, obj.Object{"model": id}); err == nil {
			t.Errorf("accepted %q for a single model", id)
		}
	}
}

func TestReadLegacyOverrideDefaults(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	path := Path("session.json")
	if err := files.Write(path, []byte(`{"model":"a","model_defaults":{"reasoning_effort":"high"},"model_options":{"b":{"send_reasoning":true,"mid_turn_steering":true,"prompt_cache_key":false}}}`)); err != nil {
		t.Fatal(err)
	}
	c, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.SetModel("b"); err != nil {
		t.Fatal(err)
	}
	if err = c.SetModel("a"); err != nil || c.SendReasoning != nil || c.Steering != nil || !c.Cache {
		t.Fatal(c.SendReasoning, c.Steering, c.Cache, err)
	}
}

func TestCustomWindowDoesNotOverwriteScopedModel(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const id = "openrouter:latest"
	s := obj.Object{"provider": Chat, "api_base": "https://local.test/v1", "model": id, "model_options": obj.Object{
		id: obj.Object{"context_window": 54321}, "*": obj.Object{"context_window": 23456},
	}}
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
	for i, model := range []string{id, "openai:latest", "codex:latest", "llama:latest", ":" + id} {
		c, err := New(t.TempDir(), true, s, obj.Object{"model": model})
		if err != nil {
			t.Fatal(err)
		}
		if c.Window != 23456 {
			t.Errorf("%s inherited another model's window %d", model, c.Window)
		}
		if err = c.SetWindow(fmt.Sprint(65432 + i)); err != nil {
			t.Fatal(err)
		}
		if err = c.SaveWindow(s); err != nil {
			t.Fatal(err)
		}
		if err = c.SetModel(model); err != nil || c.Window != 65432+i {
			t.Errorf("%s reselected window=%d err=%v", model, c.Window, err)
		}
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Get("model_options").Get(id).Int("context_window"); got != 54321 {
		t.Errorf("official model changed to %d", got)
	}
	c, err := New(t.TempDir(), true, loaded, nil)
	if err != nil || c.Window != 65432 {
		t.Errorf("custom model after restart: window=%d err=%v", c.Window, err)
	}
}
