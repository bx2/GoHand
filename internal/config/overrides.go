package config

import (
	"slices"
	"strings"

	"gohand/internal/obj"
)

// Options applies trailing-star prefixes from shortest to longest, then
// exact IDs. At equal specificity the access-method-specific entry wins.
func (c Config) Options() obj.Object {
	if len(c.ModelOptions) == 0 {
		return nil
	}
	scope := strings.TrimSuffix(c.OptionKey(), c.Model)
	var patterns []string
	for key := range c.ModelOptions {
		id := strings.TrimPrefix(key, scope)
		if prefix, ok := strings.CutSuffix(id, "*"); ok && strings.HasPrefix(c.Model, prefix) {
			patterns = append(patterns, id)
		}
	}
	// Two matching prefixes of equal length must be identical.
	slices.SortFunc(patterns, func(a, b string) int { return len(a) - len(b) })
	var out obj.Object
	for _, id := range append(slices.Compact(patterns), c.Model) {
		if entry := c.ModelOptions.Get(id); entry != nil {
			out = mergeOptions(out, entry)
		}
		if scope != "" {
			if entry := c.ModelOptions.Get(scope + id); entry != nil {
				out = mergeOptions(out, entry)
			}
		}
	}
	return out
}

// Merge nested request parameters without modifying a session's defaults
// or another model's inherited fields. Arrays and scalar values replace.
func mergeOptions(base, override obj.Object) obj.Object {
	result := base.With(override)
	for key, value := range override {
		if sub := obj.As(value); sub != nil && base.Get(key) != nil {
			result[key] = mergeOptions(base.Get(key), sub)
		}
	}
	return result
}
