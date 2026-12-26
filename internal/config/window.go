package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gohand/internal/obj"
)

// A preset is a local compaction budget, not an API parameter.
type WindowPreset struct {
	Name   string
	Tokens int
}

func windowPresets(raw any) ([]WindowPreset, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	var sizes []int
	if err != nil || json.Unmarshal(data, &sizes) != nil {
		return nil, fmt.Errorf("expected an array of token counts")
	}
	levels := make([]WindowPreset, len(sizes))
	for i, n := range sizes {
		if n <= 0 || i > 0 && n <= sizes[i-1] {
			return nil, fmt.Errorf("token counts must be positive and strictly increasing")
		}
		name := strconv.Itoa(n)
		switch {
		case i == 0:
			name = "default"
		case i == len(sizes)-1:
			name = "maximum"
		case i == 1:
			name = "extended"
		}
		levels[i] = WindowPreset{name, n}
	}
	return levels, nil
}

func (c Config) Windows() []WindowPreset {
	levels, _ := windowPresets(c.Options()["context_presets"])
	return levels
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
	tokens, err := strconv.Atoi(name)
	if err != nil || tokens <= 0 {
		tokens = 0
		names := []string{"a positive token count"}
		for _, p := range c.Windows() {
			if p.Name == name {
				tokens = p.Tokens
				break
			}
			names = append(names, p.Name)
		}
		if tokens == 0 {
			return fmt.Errorf("invalid window %q for %s: choose %s", name, c.Model, strings.Join(names, " or "))
		}
	}
	c.SetWindowTokens(tokens)
	return nil
}

// SetWindowTokens saves the resolved budget, even for custom sizes or when
// another terminal has changed the preset names in the saved session.
func (c *Config) SetWindowTokens(tokens int) {
	c.Window = tokens
	// Copy on write: a rejected session update must leave the prior settings intact.
	key := c.OptionKey()
	opts := c.ModelOptions.Get(key).With(obj.Object{"context_window": tokens})
	c.ModelOptions = c.ModelOptions.With(obj.Object{key: opts})
}

// Save only this model's window, preserving edits made outside this session.
func (c Config) SaveWindow(settings obj.Object) error {
	key := c.OptionKey()
	var savedOptions obj.Object
	edit := func(o obj.Object) {
		models := o.Get("model_options")
		opts := models.Get(key).With(obj.Object{"context_window": c.Window})
		savedOptions = models.With(obj.Object{key: opts})
		o["model_options"] = savedOptions
	}
	scoped := IsScopedOption(key)
	if !scoped {
		saved, err := c.updateEndpoint(edit)
		if !saved || err != nil {
			return err
		}
	} else if err := Update(func(o obj.Object) error { edit(o); return nil }); err != nil {
		return err
	}
	if settings != nil && (scoped || c.MatchesEndpoint(settings)) {
		settings["model_options"] = savedOptions
	}
	return nil
}
