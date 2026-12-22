package config

import (
	"math"
	"slices"
	"testing"
	"time"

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
		{DefaultModel, "ultrafast", 300000, 100000, 100000, 100000, 14.52},
		{PersistentModel, "fast", 100000, 0, 0, 100000, 9.6},
		{"gpt-5.5", "priority", 100000, 0, 0, 100000, 8.75},
	} {
		c := Config{Provider: Responses, Model: tc.model, Tier: tc.tier}
		got, known := c.Cost(tc.in, tc.cached, tc.written, tc.out)
		if !known || math.Abs(got-tc.want) > 1e-10 {
			t.Errorf("%s %s: cost=%v, known=%t want %v", tc.model, tc.tier, got, known, tc.want)
		}
	}
	end := time.Date(2027, 3, 1, 8, 0, 0, 0, time.UTC)
	if ultraFactor("gpt-6.2-sol", end.Add(-time.Second)) != 1.5 || ultraFactor("gpt-6.2-sol", end) != 3 {
		t.Error("wrong Ultrafast promotional cutoff")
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

func TestTemporarySpeedFollowsItsScope(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	const local = "gpt-6.2-sol"
	c, err := New(t.TempDir(), true, obj.Object{"model": PersistentModel, "service_tier": "ultrafast", "model_options": obj.Object{local: obj.Object{"service_tier": "default"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.OverrideSpeed("fast"); err != nil || c.SessionTier() != "" {
		t.Fatal("original model does not offer ultrafast", c.SessionTier(), err)
	}
	if err := c.SetModel(local); err != nil || c.SessionTier() != "default" {
		t.Fatal("overrode an independent model's speed", c.SessionTier(), err)
	}
	if err := c.SetSpeed("fast"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModel("gpt-6.1-sol"); err != nil || c.Tier != "fast" || c.SessionTier() != "ultrafast" {
		t.Fatal("lost the saved default under a temporary tier", c.Tier, c.SessionTier(), err)
	}
	if err := c.SetSpeed("standard"); err != nil || c.SessionTier() != "default" {
		t.Fatal("did not supersede the temporary speed", c.SessionTier(), err)
	}
}
