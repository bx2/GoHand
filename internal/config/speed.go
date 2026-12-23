package config

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gohand/internal/obj"
)

// Fast prices per million tokens, short context. Use the published table for
// both availability and pricing: Fast isn't a fixed multiple of Standard.
// https://developers.openai.com/api/docs/pricing
var fastPrices = map[string]struct{ input, output, cached, write float64 }{
	"gpt-6.3-astra": {16, 80, .8, 20},
	"gpt-6.2-astra": {16, 80, .8, 20},
	"gpt-6.2-sol":   {4, 20, .2, 5},
	"gpt-6.1-sol":   {4, 20, .2, 5},
	"gpt-6.1-terra": {2, 10, .1, 2.5},
	"gpt-6-astra":   {20, 100, 2, 25},
	"gpt-6-sol":     {4, 20, .4, 5},
	"gpt-6-luna":    {.2, 1, .02, .25},
	"gpt-5.6-sol":   {10, 60, 1, 12.5},
	"gpt-5.6-terra": {4, 24, .4, 5},
	"gpt-5.6-luna":  {.4, 2.4, .04, .5},
	"gpt-5.5":       {12.5, 75, 1.25, 0},
	"gpt-5.4":       {5, 30, .5, 0},
	"gpt-5.4-mini":  {1.5, 9, .15, 0},
	"gpt-5.3-codex": {3.5, 28, .35, 0},
	"gpt-5.2":       {3.5, 28, .35, 0},
	"gpt-5.1":       {2.5, 20, .25, 0},
	"gpt-4.1":       {3.5, 14, .875, 0},
	"gpt-4.1-mini":  {.7, 2.8, .175, 0},
	"gpt-4o":        {4.25, 17, 2.125, 0},
	"gpt-4o-mini":   {.25, 1, .125, 0},
}

func fastModel(id string) string {
	switch id {
	case "gpt-6.3-astra-healthcare", "gpt-6.2-astra-healthcare", "gpt-6.2-sol-healthcare", "gpt-6.1-sol-healthcare", "gpt-6.1-terra-healthcare", "gpt-6-astra-healthcare", "gpt-6-luna-healthcare":
		return strings.TrimSuffix(id, "-healthcare")
	}
	return id
}

// Ultrafast prices relative to Fast. The GPT-6.2 promotion ends at
// midnight Pacific time on March 1, 2027.
func ultraFactor(id string, now time.Time) float64 {
	switch id {
	case "gpt-6.2-astra", "gpt-6.2-sol":
		if now.Before(time.Date(2027, time.March, 1, 8, 0, 0, 0, time.UTC)) {
			return 1.5
		}
		return 3
	case "gpt-6-astra", "gpt-6.1-sol":
		return 3
	}
	return 0
}

func (c Config) Speeds() []string {
	if c.Provider != Responses {
		return nil
	}
	id := BaseModel(c.Model)
	if _, ok := fastPrices[fastModel(id)]; !ok {
		return nil
	}
	if ultraFactor(id, time.Now()) > 0 {
		return []string{"standard", "fast", "ultrafast"}
	}
	return []string{"standard", "fast"}
}

// Speed is the selected speed, not the tier ultimately served. Keep the
// existing wire value for saved sessions, including legacy Priority requests.
func (c Config) Speed() string {
	switch c.Tier {
	case "", "auto", "default":
		return "standard"
	case "priority":
		return "fast"
	}
	return c.Tier
}

func (c Config) Accelerated() bool {
	return c.Provider == Responses && (c.Speed() == "fast" || c.Speed() == "ultrafast")
}

func (c Config) supportedTier() string {
	if c.Accelerated() && !slices.Contains(c.Speeds(), c.Speed()) {
		return ""
	}
	return c.Tier
}

// A resume flag changes either one model's tier or the shared default.
// Track the original value only in memory until that scope is edited.
type speedOverride struct{ model, original string }

func (c Config) speedScope() string {
	if c.Options()["service_tier"] != nil {
		return c.OptionKey()
	}
	return ""
}

func (c *Config) OverrideSpeed(speed string) error {
	prior := speedOverride{c.speedScope(), c.Tier}
	// The current model may not offer the saved default (e.g. Ultrafast).
	if prior.model == "" && c.Defaults["service_tier"] != nil {
		prior.original = c.Defaults.String("service_tier")
	}
	if err := c.SetSpeed(speed); err != nil {
		return err
	}
	c.temporarySpeed = &prior
	return nil
}

// SessionTier is the tier expected on disk after an explicit model switch.
func (c Config) SessionTier() string {
	if prior := c.temporarySpeed; prior != nil && prior.model == c.speedScope() {
		c.Tier = prior.original
		return c.supportedTier()
	}
	return c.Tier
}

func (c *Config) SetSpeed(speed string) error {
	offered := c.Speeds()
	if len(offered) == 0 {
		return fmt.Errorf("speed controls require a supported OpenAI Responses model (current: %s)", c.Model)
	}
	if !slices.Contains(offered, speed) {
		return fmt.Errorf("invalid speed %q for %s: choose %s", speed, c.Model, strings.Join(offered, " or "))
	}
	if prior := c.temporarySpeed; prior != nil && prior.model == c.speedScope() {
		c.temporarySpeed = nil
	}
	c.Tier = speed
	if speed == "standard" {
		// An omitted tier inherits the OpenAI project default, which may be Fast.
		c.Tier = "default"
	}
	// Keep an explicit per-model preference local to that model. Copy the
	// maps so a rejected session update can't change the active settings.
	key := c.OptionKey()
	opts := c.ModelOptions.Get(key)
	if opts["service_tier"] != nil || c.ModelOptions.Get(c.Model)["service_tier"] != nil {
		c.ModelOptions = c.ModelOptions.With(obj.Object{key: opts.With(obj.Object{"service_tier": c.Tier})})
	} else if c.Defaults != nil {
		c.Defaults = c.Defaults.With(obj.Object{"service_tier": c.Tier})
	}
	return nil
}

func (c Config) acceleratedRates(in int) obj.Object {
	id := BaseModel(c.Model)
	price, ok := fastPrices[fastModel(id)]
	if !ok {
		return nil
	}
	unit := 1e-6
	if c.Speed() == "ultrafast" {
		unit *= ultraFactor(id, time.Now())
		if unit == 0 {
			return nil
		}
	}
	// The models with cache write pricing also have long-context rates.
	if price.write > 0 && in > 272000 {
		price.input *= 2
		price.cached *= 2
		price.write *= 2
		price.output *= 1.5
	}
	rate := obj.Object{"input": price.input * unit, "cached_input": price.cached * unit, "output": price.output * unit}
	if price.write > 0 {
		rate["cache_write"] = price.write * unit
	}
	return rate
}
