package model

import (
	"testing"

	"gohand/internal/config"
)

func TestRouterCacheIsOptIn(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	settings := Item{"provider": "openrouter", "model_options": Item{
		"openrouter:*":           Item{"send_reasoning": false},
		"openrouter:anthropic/*": Item{"request_extra": Item{"cache_control": Item{"type": "ephemeral"}}},
	}}
	c, err := config.New(t.TempDir(), true, settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Config: c, Prompt: "system", Items: []Item{{"role": "assistant", "content": "answer", "reasoning": "old"}}}
	body := r.Body(false, false)
	if body.Get("cache_control")["type"] != "ephemeral" || body.Objects("messages")[1]["reasoning"] != nil || body.Objects("messages")[0]["content"] != "system" {
		t.Fatal(body)
	}
	if err := r.Config.SetModel("openrouter/auto-code"); err != nil {
		t.Fatal(err)
	}
	if b := r.Body(false, false); b["cache_control"] != nil {
		t.Fatal(b)
	}
}

func TestChatWireCapabilities(t *testing.T) {
	r := request(t, config.Chat, "https://example.test")
	r.Config.MaxOutput = 10
	r.Items = []Item{{"role": "assistant", "reasoning": "prior", "tool_calls": []Item{{"id": "call"}}}}
	for _, tc := range []struct {
		id, limit            string
		effort, replay, fill bool
	}{
		{"openai/gpt-5.5:fast", "max_completion_tokens", true, false, false},
		{"o3", "max_completion_tokens", true, false, false},
		{"google/gemini-3.1", "max_tokens", true, false, false},
		{"qwen/qwen3", "max_tokens", true, true, false},
		{"deepseek/deepseek-r1", "max_tokens", false, true, true},
		{"moonshotai/kimi-k2.5", "max_tokens", false, true, true},
		{"z-ai/glm-5", "max_tokens", false, true, true},
		{"vendor/unknown", "max_tokens", false, false, false},
	} {
		r.Config.Model = tc.id
		b := r.Body(false, false)
		m := b.Objects("messages")[1]
		if b.Int(tc.limit) != 10 || (b["reasoning_effort"] != nil) != tc.effort || (m["reasoning"] == "prior") != tc.replay || (m["reasoning_content"] == "prior") != tc.fill {
			t.Errorf("%s: %v", tc.id, b)
		}
	}
}

func TestCatalogSteeringOverrides(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	cl := NewClient()
	r := Request{Steerable: true, Config: config.Config{Provider: config.Responses, Base: config.OpenAI, Model: config.DefaultModel}}
	if !cl.useWS(r) {
		t.Fatal("missing automatic steering")
	}
	r.Config.Model = "custom"
	if cl.useWS(r) {
		t.Fatal("unknown model enabled steering")
	}
	c, err := config.New(t.TempDir(), true, Item{"auth": "api_key", "model_options": Item{
		"openai:*":      Item{"mid_turn_steering": false, "prompt_cache_key": false},
		"openai:custom": Item{"mid_turn_steering": true},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Config = c
	if cl.useWS(r) || r.Body(false, false)["prompt_cache_key"] != nil {
		t.Fatal("override ignored")
	}
	if err := r.Config.SetModel("custom"); err != nil || !cl.useWS(r) {
		t.Fatal("exact steering override ignored", err)
	}
}

func TestInheritedChatOptions(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, Item{"provider": "openrouter", "request_extra": Item{
		"stream_options": Item{"include_obfuscation": false}, "reasoning": Item{"exclude": true},
	}, "model_options": Item{config.RouterModel: Item{"request_extra": Item{"temperature": 0.1}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Config: c}
	b := r.Body(false, false)
	if reasoning := b.Get("reasoning"); reasoning["effort"] != "high" || !reasoning.Bool("exclude") {
		t.Errorf("lost selected effort: %v", reasoning)
	}
	if opts := b.Get("stream_options"); !opts.Bool("include_usage") || opts["include_obfuscation"] != false {
		t.Errorf("lost usage: %v", opts)
	}
	if _, ok := r.Body(false, true)["stream_options"]; ok {
		t.Error("unsupported stream options returned on retry")
	}
	r.Config.Extra = Item{"reasoning": Item{"max_tokens": 128}, "stream_options": Item{"include_usage": false}}
	b = r.Body(false, false)
	if b.Get("reasoning")["effort"] != nil || b.Get("stream_options")["include_usage"] != false {
		t.Fatal(b)
	}
}

func TestEndpointChangeDoesNotRequestPaidTier(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	s := Item{"api_base": "https://proxy.test/v1", "service_tier": "fast", "model_options": Item{
		config.DefaultModel: Item{"service_tier": "default"},
	}}
	for _, tc := range []struct{ model, speed, want string }{
		{config.DefaultModel, "", "default"},
		{config.PersistentModel, "", ""},
		{config.DefaultModel, "fast", "priority"},
	} {
		c, err := config.New(t.TempDir(), true, s, Item{"api_base": config.OpenAI, "auth": "api_key", "model": tc.model, "speed": tc.speed})
		if err != nil {
			t.Fatal(err)
		}
		if got := (Request{Config: c}).Body(false, false).String("service_tier"); got != tc.want {
			t.Errorf("%s --speed %q: sent %q, want %q", tc.model, tc.speed, got, tc.want)
		}
	}
}
