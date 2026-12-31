package config

import (
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestSpeedModelChanges(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := New(t.TempDir(), true, nil, nil)
	if err != nil || c.Tier != "" || !slices.Equal(c.Speeds(), []string{"standard", "fast", "ultrafast"}) {
		t.Fatal(c.Speeds(), c.Tier, err)
	}
	if err := c.SetSpeed("ultrafast"); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{PersistentModel, "gpt-5.3-codex", "gpt-6.1-sol-healthcare", "unlisted"} {
		if err := c.SetModel(model); err != nil || c.Speed() != "standard" || c.SetSpeed("ultrafast") == nil {
			t.Fatalf("model=%s selected speed=%s err=%v", model, c.Speed(), err)
		}
	}
	if err := c.SetModel(DefaultModel); err != nil || c.Speed() != "ultrafast" {
		t.Fatal(c.Speed(), err)
	}
	if err := c.SetSpeed("standard"); err != nil || c.Tier != "default" || c.Effort != "high" {
		t.Fatal(c.Tier, c.Effort, err)
	}
	c, err = New(t.TempDir(), true, obj.Object{"service_tier": "priority"}, nil)
	if err != nil || c.Speed() != "fast" || c.Tier != "priority" {
		t.Fatal("existing Priority config was not preserved", c.Tier, err)
	}
	c, err = New(t.TempDir(), true, obj.Object{"service_tier": "ultrafast"}, obj.Object{"provider": "openrouter"})
	if err != nil || len(c.Speeds()) > 0 || c.Tier != "" || c.SetSpeed("fast") == nil {
		t.Fatal("speed leaked to OpenRouter", c.Tier, err)
	}
}

func resumedTier(t *testing.T, c Config) string {
	t.Helper()
	path := Path("session.json")
	if err := files.WriteJSON(path, c.SaveView()); err != nil {
		t.Fatal(err)
	}
	next, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	return next.Tier
}

func TestModelSwitchResumesDestinationTierWithoutStartupSpeed(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	for _, tc := range []struct{ speed, source, destination, live, resumed string }{
		{"standard", "priority", "default", "default", "default"},
		{"fast", "default", "priority", "fast", "priority"},
		{"ultrafast", "default", "priority", "priority", "priority"},
		{"standard", "priority", "ultrafast", "default", ""},
	} {
		settings := obj.Object{"auth": "api_key", "model_options": obj.Object{
			DefaultModel:    obj.Object{"service_tier": tc.source},
			PersistentModel: obj.Object{"service_tier": tc.destination},
		}}
		c, err := New(t.TempDir(), true, settings, obj.Object{"speed": tc.speed})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetModel(PersistentModel); err != nil {
			t.Fatal(err)
		}
		if tier := resumedTier(t, c); c.Tier != tc.live || tier != tc.resumed {
			t.Errorf("speed=%s %s -> %s: live=%q resumed=%q, want %q and %q", tc.speed, tc.source, tc.destination, c.Tier, tier, tc.live, tc.resumed)
		}
	}
}

func TestStartupSpeedDoesNotBecomeLegacySessionDefault(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c := Config{Provider: Responses, Model: DefaultModel, Tier: "default"}
	if err := c.OverrideSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModel(PersistentModel); err != nil {
		t.Fatal(err)
	}
	if saved := c.SaveView(); c.Tier != "fast" || saved.Tier != "default" {
		t.Fatalf("live=%q saved=%q", c.Tier, saved.Tier)
	}
}

func TestLegacySessionTierSurvivesModelRoundTrip(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	for _, speed := range []string{"standard", "fast"} {
		c := defaults()
		c.Tier = "default"
		c.ModelOptions = obj.Object{PersistentModel: obj.Object{"service_tier": "priority"}}
		if err := c.OverrideSpeed(speed); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ model, tier string }{{PersistentModel, "priority"}, {DefaultModel, "default"}} {
			if err := c.SetModel(tc.model); err != nil {
				t.Fatal(err)
			}
			if tier := resumedTier(t, c); c.Speed() != speed || tier != tc.tier {
				t.Errorf("%s: live speed=%q resumed tier=%q, want %q and %q", tc.model, c.Speed(), tier, speed, tc.tier)
			}
		}
	}
}

func TestSpeedPrices(t *testing.T) {
	for _, tc := range []struct {
		model, tier              string
		in, cached, written, out int
		want                     float64
	}{
		{DefaultModel, "default", 1000, 100, 200, 30, .00221},
		{DefaultModel, "fast", 1000, 100, 200, 30, .00442},
		{DefaultModel, "ultrafast", 1000, 100, 200, 30, .01326},
		{DefaultModel, "priority", 272000, 0, 0, 0, 1.088},
		{DefaultModel, "fast", 272001, 0, 0, 0, 2.176008},
		{DefaultModel, "ultrafast", 300000, 100000, 100000, 100000, 14.52},
		{PersistentModel, "fast", 100000, 0, 0, 100000, 9.6},
		{"gpt-5.5", "priority", 100000, 0, 0, 100000, 8.75},
		{"gpt-5.5", "fast", 300000, 0, 100000, 100000, 11.25},
	} {
		c := Config{Provider: Responses, Model: tc.model, Tier: tc.tier}
		got, known := c.Cost(tc.in, tc.cached, tc.written, tc.out)
		if !known || math.Abs(got-tc.want) > 1e-10 {
			t.Errorf("%s %s: cost=%v, known=%t want %v", tc.model, tc.tier, got, known, tc.want)
		}
	}
}

func TestSpeedPromotion(t *testing.T) {
	end := time.Date(2027, 3, 1, 8, 0, 0, 0, time.UTC)
	for _, model := range []string{"gpt-6.2-sol", "gpt-6.2-astra"} {
		c := Config{Provider: Responses, Model: model}
		tier := c.speedTier()
		if !slices.Contains(c.Speeds(), "ultrafast") || tier.ultraFactor(end.Add(-time.Nanosecond)) != 1.5 || tier.ultraFactor(end) != 3 {
			t.Errorf("%s: wrong Ultrafast availability or promotional cutoff", model)
		}
	}
}

func TestSpeedFastAliases(t *testing.T) {
	for _, model := range []string{"gpt-6-astra", "gpt-6-luna", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra"} {
		base := Config{Provider: Responses, Model: model, Tier: "fast"}
		alias := base
		alias.Model += "-healthcare"
		if got := alias.Speeds(); !slices.Equal(got, []string{"standard", "fast"}) {
			t.Errorf("%s: speeds=%v", alias.Model, got)
		}
		for _, in := range []int{272000, 272001} {
			if got, want := alias.Rates(in), base.Rates(in); len(got) == 0 || !maps.Equal(got, want) {
				t.Errorf("%s at %d tokens: rates=%v want %v", alias.Model, in, got, want)
			}
		}
		alias.Tier = "ultrafast"
		if alias.Rates(0) != nil {
			t.Errorf("%s inherited Ultrafast pricing", alias.Model)
		}
	}
}

func TestSessionSpeedLeavesModelDefaultsAlone(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	settings := obj.Object{"service_tier": "fast", "model_options": obj.Object{
		DefaultModel: obj.Object{"service_tier": "ultrafast", "reasoning_effort": "low"},
	}}
	if err := Save(settings); err != nil {
		t.Fatal(err)
	}
	c, err := New(dir, true, settings, nil)
	if err != nil || c.Speed() != "ultrafast" {
		t.Fatal(c.Speed(), err)
	}
	if err = c.SetSpeed("standard"); err != nil {
		t.Fatal(err)
	}
	if err = c.SetModel(PersistentModel); err != nil || c.Speed() != "fast" {
		t.Fatal("changed another model's speed", c.Speed(), err)
	}
	if err = c.SetModel(DefaultModel); err != nil || c.Speed() != "standard" {
		t.Fatal("restored the old paid speed", c.Speed(), err)
	}
	saved, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []obj.Object{settings, saved} {
		got, err := New(dir, true, opts, nil)
		if err != nil || got.Tier != "ultrafast" || got.Effort != "low" || opts["service_tier"] != "fast" {
			t.Fatal(opts, err)
		}
	}
}
