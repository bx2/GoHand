package config

import (
	"cmp"
	"slices"
	"strings"

	"gohand/internal/obj"
)

// Escape a literal reserved prefix with one leading colon. Repeat the
// escape for IDs such as ":openai:latest"; leave other local tags alone.
func reservedPrefix(key string) bool {
	prefix, _, ok := strings.Cut(strings.TrimLeft(key, ":"), ":")
	return ok && (prefix == "codex" || prefix == "openai" || prefix == "openrouter")
}

func splitOptionKey(key string) (scope, id string) {
	if !reservedPrefix(key) {
		return "", key
	}
	scope, id, _ = strings.Cut(key, ":")
	return scope, id
}

func IsScopedOption(key string) bool {
	scope, _ := splitOptionKey(key)
	return scope != ""
}

// ScopedOptions excludes bare model IDs that belong to a different endpoint.
func ScopedOptions(options obj.Object) obj.Object {
	out := obj.Object{}
	for key, v := range options {
		if IsScopedOption(key) {
			out[key] = v
		}
	}
	return out
}

// --api-base carries exact-model limits and explicit Standard caps to
// compatible endpoints, but not wildcard policies or paid tiers.
func optionsForNewBase(options obj.Object) obj.Object {
	out := ScopedOptions(options)
	for key, v := range options {
		if !IsScopedOption(key) && !strings.HasSuffix(key, "*") {
			limits := obj.As(v).Pick("context_window", "context_presets", "max_output_tokens", "image_max_bytes")
			if obj.As(v).String("service_tier") == "default" {
				limits["service_tier"] = "default"
			}
			if len(limits) > 0 {
				out[key] = limits
			}
		}
	}
	return out
}

func (c Config) Options() obj.Object { return c.options(nil) }

// Resolve defaults and matches in one pass. An intermediate scalar or null
// can replace an object, so combining matches first would revive old fields.
func (c Config) options(base obj.Object) obj.Object {
	if len(c.ModelOptions) == 0 {
		return base
	}
	scope := c.optionScope()
	type match struct {
		key    string
		length int
		scoped bool
	}
	var matches []match
	for key := range c.ModelOptions {
		owner, id := splitOptionKey(key)
		if owner != "" && owner != scope {
			continue
		}
		prefix, wild := strings.CutSuffix(id, "*")
		length := len(c.Model) + 1 // exact IDs outrank every matching prefix
		if wild {
			if !strings.HasPrefix(c.Model, prefix) {
				continue
			}
			length = len(prefix)
		} else if c.Model != id {
			continue
		}
		matches = append(matches, match{key, length, owner != ""})
	}
	slices.SortFunc(matches, func(a, b match) int {
		if a.length != b.length {
			return cmp.Compare(a.length, b.length)
		}
		if a.scoped == b.scoped {
			return 0
		}
		if a.scoped {
			return 1
		}
		return -1
	})
	for _, m := range matches {
		base = mergeOptions(base, c.ModelOptions.Get(m.key))
	}
	return base
}

// Arrays and scalar values replace. Never mutate the session defaults.
func mergeOptions(base, override obj.Object) obj.Object {
	result := base.With(override)
	for key, value := range override {
		if sub := obj.As(value); sub != nil && base.Get(key) != nil {
			result[key] = mergeOptions(base.Get(key), sub)
		}
	}
	return result
}
