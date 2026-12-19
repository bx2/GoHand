package config

import (
	"fmt"
	"maps"
	"strings"

	"gohand/internal/files"
	"gohand/internal/obj"
)

// A preset sets GoHand's local compaction budget, not an API parameter or
// a guarantee of how much input an account can send. Codex documents these
// defaults and an opt-in 872K window for Astra 6.3 and Sol 6.2.
// https://developers.openai.com/codex/models
type WindowPreset struct {
	Name   string
	Tokens int
}

func (c Config) Windows() []WindowPreset {
	if c.Provider != Responses {
		return nil
	}
	switch c.Model {
	case PersistentModel:
		return []WindowPreset{{"default", 272000}, {"extended", 500000}, {"maximum", 872000}}
	case "gpt-6.2-sol":
		return []WindowPreset{{"default", 500000}, {"maximum", 872000}}
	}
	return nil
}

func (c Config) WindowName() string {
	for _, p := range c.Windows() {
		if p.Tokens == c.Window {
			return p.Name
		}
	}
	return "custom"
}

func (c *Config) SetWindow(name string) error {
	levels := c.Windows()
	if len(levels) == 0 {
		return fmt.Errorf("context window presets are unavailable for %s", c.Model)
	}
	var names []string
	for _, p := range levels {
		if p.Name == name {
			c.Window = p.Tokens
			// Use the existing per-model override so catalog refreshes and
			// model changes cannot replace a chosen window. Do not mutate
			// the original config if a session update later fails.
			opts := c.ModelOptions.Get(c.Model).With(obj.Object{"context_window": p.Tokens})
			c.ModelOptions = c.ModelOptions.With(obj.Object{c.Model: opts})
			return nil
		}
		names = append(names, p.Name)
	}
	return fmt.Errorf("invalid window %q for %s: choose %s", name, c.Model, strings.Join(names, " or "))
}

// Save only this model's window, preserving edits made outside this session.
func (c Config) SaveWindow(settings obj.Object) error {
	var changes obj.Object
	err := files.Update(Path("config.json"), func(o obj.Object) error {
		if Provider(o.String("provider")) != c.Provider {
			return nil
		}
		models := o.Get("model_options")
		opts := models.Get(c.Model).With(obj.Object{"context_window": c.Window})
		o["model_options"] = models.With(obj.Object{c.Model: opts})
		changes = o.Pick("model_options")
		return nil
	})
	if err == nil && settings != nil {
		maps.Copy(settings, changes)
	}
	return err
}
