package config

import (
	"testing"

	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestWindowPreferences(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	const sol = "gpt-6.2-sol"
	settings := obj.Object{"model": PersistentModel, "context_window": 120000, "model_options": obj.Object{
		PersistentModel: obj.Object{"context_window": 400000, "reasoning_effort": "high", "service_tier": "fast", "image_max_bytes": 987654},
		sol:             obj.Object{"context_window": 500000},
	}}
	if err := Save(settings); err != nil {
		t.Fatal(err)
	}
	c, err := New(dir, true, settings, nil)
	if err != nil || c.Window != 400000 || c.WindowName() != "custom" {
		t.Fatal(c.Window, err)
	}
	prior := c
	if err = c.SetWindow("maximum"); err != nil {
		t.Fatal(err)
	}
	if prior.ModelOptions.Get(PersistentModel).Int("context_window") != 400000 {
		t.Fatal("mutated the previous session settings")
	}
	if err = files.WriteJSON(Path("models.json"), obj.Object{"models": obj.Object{PersistentModel: obj.Object{"context_window": 272000}}}); err != nil {
		t.Fatal(err)
	}
	c.RefreshWindow()
	if c.Window != 872000 || c.WindowName() != "maximum" {
		t.Fatal("catalog replaced the chosen window", c.Window)
	}
	if err = files.Update(Path("config.json"), func(o obj.Object) error {
		o.Get("models").Get("overrides").Get(PersistentModel)["max_output_tokens"] = 12345
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = c.SaveWindow(settings); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []obj.Object{settings, loaded} {
		c, err := New(dir, true, source, nil)
		if err != nil || c.Window != 872000 || c.Speed() != "fast" || c.Effort != "high" || c.MaxOutput != 12345 || c.ImageLimit != 987654 {
			t.Fatalf("lost settings: %+v, %v", c, err)
		}
		if err = c.SetModel(sol); err != nil || c.Window != 500000 || c.WindowName() != "default" || c.SetWindow("extended") == nil {
			t.Fatal(c.Window, err)
		}
		if err = c.SetWindow("maximum"); err != nil || c.Window != 872000 {
			t.Fatal(c.Window, err)
		}
		if err = c.SetWindow("default"); err != nil || c.Window != 500000 {
			t.Fatal(c.Window, err)
		}
		if err = c.SetModel(DefaultModel); err != nil || c.Window != 120000 || len(c.Windows()) != 0 || c.SetWindow("maximum") == nil {
			t.Fatal(c.Window, err)
		}
		if err = c.SetModel(PersistentModel); err != nil || c.Window != 872000 || c.Speed() != "fast" {
			t.Fatal(c.Window, c.Tier, err)
		}
	}
}

func TestWindowDoesNotChangeOtherProvider(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	settings := obj.Object{"provider": "openrouter"}
	if err := Save(settings); err != nil {
		t.Fatal(err)
	}
	c := Config{Model: PersistentModel, Provider: Chat}
	if len(c.Windows()) != 0 || c.SetWindow("default") == nil {
		t.Fatal("unexpected presets for OpenRouter")
	}
	c.Provider = Responses
	if err := c.SetWindow("extended"); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveWindow(settings); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil || loaded["model_options"] != nil || settings["model_options"] != nil {
		t.Fatal(loaded, settings, err)
	}
}

func TestWindowDoesNotChangeOtherEndpoint(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	dir := t.TempDir()
	settings := obj.Object{"model": PersistentModel, "model_options": obj.Object{
		PersistentModel: obj.Object{"context_window": 272000},
	}}
	if err := Save(settings); err != nil {
		t.Fatal(err)
	}
	c, err := New(dir, true, settings, obj.Object{"api_base": "https://different.example/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetWindow("maximum"); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveWindow(settings); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, defaults := range []obj.Object{loaded, settings} {
		fresh, err := New(dir, true, defaults, nil)
		if err != nil || c.Window != 872000 || fresh.Window != 272000 {
			t.Fatalf("session %s: %d; next session %s: %d; %v", c.Base, c.Window, fresh.Base, fresh.Window, err)
		}
	}
}
