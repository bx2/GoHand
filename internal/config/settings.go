package config

import (
	"fmt"
	"maps"
	"strings"

	"gohand/internal/files"
	"gohand/internal/obj"
)

// Personal config group -> on-disk key -> flat runtime and legacy key.
// Session snapshots and CLI settings keep the flat representation.
var settingGroups = map[string]map[string]string{
	"defaults": {
		"provider":         "provider",
		"model":            "model",
		"reasoning_effort": "reasoning_effort",
		"service_tier":     "service_tier",
	},
	"globals": {
		"system_prompt_path": "system_prompt_path",
		"agents_path":        "global_agents_path",
	},
	"api": {
		"base_url":          "api_base",
		"auth":              "auth",
		"key_env":           "api_key_env",
		"extra_params":      "request_extra",
		"resend_reasoning":  "send_reasoning",
		"mid_turn_steering": "mid_turn_steering",
		"prompt_cache_key":  "prompt_cache_key",
	},
	"limits": {
		"context_window":    "context_window",
		"max_output_tokens": "max_output_tokens",
		"max_image_bytes":   "image_max_bytes",
		"max_cost_usd":      "max_cost_usd",
	},
	"network": {
		"preconnect":             "preconnect",
		"request_max_retries":    "request_max_retries",
		"stream_max_retries":     "stream_max_retries",
		"retry_until_connected":  "unbounded_connection_retries",
		"retry_budget_s":         "retry_budget_s",
		"stream_idle_timeout_ms": "stream_idle_timeout_ms",
	},
	"terminal": {
		"theme":             "theme",
		"editor_mode":       "editor_mode",
		"reasoning_display": "thinking",
		"mouse":             "mouse",
		"image_previews":    "image_previews",
		"notifications":     "notify",
	},
	"sessions": {
		"auto_titles":      "session_titles",
		"progress_updates": "progress_updates",
	},
	"subagents": {
		"actors":        "actors",
		"private_lines": "private_lines",
	},
	"shell": {
		"timeout_s":   "bash_timeout_s",
		"environment": "shell_environment_policy",
	},
	"models": {
		"catalog_url": "model_catalog_url",
		"overrides":   "model_options",
	},
	"debug": {
		"trace_requests": "trace_requests",
	},
}

// Rename fields inside objects that stay nested in both representations.
func renameFields(o obj.Object, loading bool) {
	rename := func(m obj.Object, disk, runtime string) {
		if !loading {
			disk, runtime = runtime, disk
		}
		if v, ok := m[disk]; ok {
			m[runtime] = v
			delete(m, disk)
		}
	}
	rename(o.Get("compaction"), "use_custom_threshold", "enabled")
	for _, entry := range o.Get("model_options") {
		rename(obj.As(entry), "max_image_bytes", "image_max_bytes")
		rename(obj.As(entry), "extra_params", "request_extra")
		rename(obj.As(entry), "resend_reasoning", "send_reasoning")
	}
}

func flattenSettings(o obj.Object) error {
	for name, keys := range settingGroups {
		if _, ok := o[name]; !ok {
			continue
		}
		group := o.Get(name)
		if group == nil {
			return fmt.Errorf("%s must be an object", name)
		}
		// Accept the original grouped spelling as well as the flat key.
		if name == "globals" {
			if v, ok := group["global_agents_path"]; ok {
				o["global_agents_path"] = v
			}
		}
		for disk, runtime := range keys {
			if v, ok := group[disk]; ok {
				o[runtime] = v
			}
		}
		delete(o, name)
	}
	renameFields(o, true)
	for key, entry := range o.Get("model_options") {
		if strings.Contains(strings.TrimSuffix(key, "*"), "*") {
			return fmt.Errorf("models.overrides.%s: only a single trailing * is supported", key)
		}
		if _, err := windowPresets(obj.As(entry)["context_presets"]); err != nil {
			return fmt.Errorf("models.overrides.%s.context_presets: %w", key, err)
		}
	}
	return nil
}

func groupSettings(o, original obj.Object) {
	// Edits can retain references to runtime values (for example, SaveWindow).
	if c := o.Get("compaction"); c != nil {
		o["compaction"] = maps.Clone(c)
	}
	if models := maps.Clone(o.Get("model_options")); models != nil {
		for id, entry := range models {
			if opts := obj.As(entry); opts != nil {
				models[id] = maps.Clone(opts)
			}
		}
		o["model_options"] = models
	}
	renameFields(o, false)
	for name, keys := range settingGroups {
		// Preserve unknown settings, but don't restore known fields deleted by the edit.
		group := obj.Object{}
		maps.Copy(group, original.Get(name))
		if name == "globals" {
			delete(group, "global_agents_path")
		}
		for disk, runtime := range keys {
			delete(group, disk)
			if v, ok := o[runtime]; ok {
				group[disk] = v
				delete(o, runtime)
			}
		}
		if len(group) > 0 {
			o[name] = group
		}
	}
}

const MaxActors = 64

func Load() (obj.Object, error) {
	p, err := personalPath("config.json")
	if err != nil {
		return nil, err
	}
	s, err := files.Object(p)
	if err != nil {
		return nil, fmt.Errorf("%w. Fix it, or move the file away to start from the defaults.", err)
	}
	if err = flattenSettings(s); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if err = validateCompaction(s["compaction"]); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if v := s["actors"]; v != nil {
		n, ok := v.(float64)
		if !ok || n < 0 || n > MaxActors || n != float64(int(n)) {
			return nil, fmt.Errorf("%s: subagents.actors must be an integer from 0 to %d", p, MaxActors)
		}
	}
	if v := s["private_lines"]; v != nil {
		if _, ok := v.(bool); !ok {
			return nil, fmt.Errorf("%s: subagents.private_lines must be a boolean", p)
		}
	}
	return s, nil
}

// Update edits the same flat view returned by Load under the settings lock.
func Update(edit func(obj.Object) error) error {
	p, err := personalPath("config.json")
	if err != nil {
		return err
	}
	return files.Update(p, func(o obj.Object) error {
		original := maps.Clone(o)
		if err := flattenSettings(o); err != nil {
			return err
		}
		if err := edit(o); err != nil {
			return err
		}
		groupSettings(o, original)
		return nil
	})
}
