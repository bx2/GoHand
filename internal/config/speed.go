package config

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gohand/internal/obj"
)

// Fast uses published per-token rates, not a fixed multiple of Standard.
// Ultrafast factors are relative to Fast. https://developers.openai.com/api/docs/pricing
type speedTier struct {
	Fast            obj.Object `json:"fast,omitempty"`
	FastAlias       string     `json:"fast_alias,omitempty"`
	UltrafastFactor float64    `json:"ultrafast_factor,omitempty"`
	PromoFactor     float64    `json:"promo_factor,omitempty"`
	PromoUntil      time.Time  `json:"promo_until,omitzero"`
}

func (c Config) speedTier() speedTier {
	tier := catalog.SpeedTiers[BaseModel(c.Model)]
	if tier.FastAlias != "" {
		// Aliases share Fast prices, not Ultrafast availability.
		tier.Fast = catalog.SpeedTiers[tier.FastAlias].Fast
	}
	return tier
}

func (tier speedTier) ultraFactor(now time.Time) float64 {
	if now.Before(tier.PromoUntil) {
		return tier.PromoFactor
	}
	return tier.UltrafastFactor
}

func (c Config) Speeds() []string {
	if c.Provider != Responses {
		return nil
	}
	tier := c.speedTier()
	if len(tier.Fast) == 0 {
		return nil
	}
	if tier.UltrafastFactor > 0 {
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

// OverrideSpeed applies a temporary startup flag without rewriting the
// model preferences restored after a provider or model switch.
func (c *Config) OverrideSpeed(speed string) error {
	offered := c.Speeds()
	if len(offered) == 0 {
		return fmt.Errorf("speed controls require a supported OpenAI Responses model (current: %s)", c.Model)
	}
	if !slices.Contains(offered, speed) {
		return fmt.Errorf("invalid speed %q for %s: choose %s", speed, c.Model, strings.Join(offered, " or "))
	}
	old := c.Tier
	c.Tier = speed
	if speed == "standard" {
		// An omitted tier inherits the OpenAI project default, which may be Fast.
		c.Tier = "default"
	}
	if c.speedOverride != speed {
		c.baseTier = old
	}
	c.speedOverride = speed
	return nil
}

// ReapplySessionSpeed restores this conversation's startup speed choice.
// A model that cannot offer it keeps its own tier until the choice returns;
// an explicit /speed replaces the choice. It is never serialized.
func (c *Config) ReapplySessionSpeed() {
	if c.speedOverride == "" {
		return
	}
	// Save the destination's own resolved tier, even on models where
	// the temporary speed is unavailable.
	c.baseTier = c.Tier
	if !slices.Contains(c.Speeds(), c.speedOverride) {
		return
	}
	c.Tier = c.speedOverride
	if c.speedOverride == "standard" {
		c.Tier = "default"
	}
}

func (c *Config) SetSpeed(speed string) error {
	if err := c.OverrideSpeed(speed); err != nil {
		return err
	}
	// An explicit choice is saved below; the startup choice is spent.
	c.speedOverride = ""
	// Keep an explicit per-model preference local to that model. Copy the
	// maps so a rejected session update can't change the active settings.
	key := c.OptionKey()
	opts := c.ModelOptions.Get(key)
	if c.Options()["service_tier"] != nil {
		c.ModelOptions = c.ModelOptions.With(obj.Object{key: opts.With(obj.Object{"service_tier": c.Tier})})
		if IsScopedOption(key) {
			// Endpoint switches reload personal settings. Remember only the
			// scoped choices made in this session, not a copy of the defaults.
			c.SessionTiers = c.SessionTiers.With(obj.Object{key: c.Tier})
		}
	} else if c.Defaults != nil {
		c.Defaults = c.Defaults.With(obj.Object{"service_tier": c.Tier})
	}
	return nil
}

func (c Config) acceleratedRates(in int) obj.Object {
	tier := c.speedTier()
	price := tier.Fast
	if len(price) == 0 {
		return nil
	}
	if long := price.Get("long"); long != nil && in > price.Int("long_above") {
		price = long
	}
	rate := price.Pick("input", "cached_input", "cache_write", "output")
	if c.Speed() == "ultrafast" {
		factor := tier.ultraFactor(time.Now())
		if factor == 0 {
			return nil
		}
		for k := range rate {
			rate[k] = rate.Number(k) * factor
		}
	}
	return rate
}
