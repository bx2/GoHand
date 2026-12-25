package session

import (
	"errors"

	"gohand/internal/config"
	"gohand/internal/files"
)

// SaveLevel depends only on the saved configuration, not the conversation.
// Patch just the selected setting under the same lock as other writers.
func (s Session) SaveLevel(c config.Config, field string) error {
	lock, err := s.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return s.SaveLevelsLocked(c, field)
}

// SaveLevelsLocked patches a batch without reacquiring a turn's writer lock.
func (s Session) SaveLevelsLocked(c config.Config, fields ...string) error {
	path := s.File("config.json")
	var saved Event
	if err := files.ReadJSON(path, &saved); err != nil {
		return err
	}
	if config.Provider(saved.String("provider")) != c.Provider || saved.String("api_base") != c.Base || saved.String("model") != c.Model {
		return errors.New("the saved model or provider differs; reopen the session before changing levels")
	}
	// Re-resolve the saved snapshot (not temporary CLI overrides) once when
	// automatic authentication has changed since the last session write.
	if err := c.CheckScope(); err != nil {
		return err
	}
	if saved.String("auth") != c.Auth || saved.String("api_key_env") != c.KeyEnv {
		return errors.New("the saved login differs; reopen the session before changing levels")
	}
	if old := saved.String("model_option_scope"); old != "" && old != c.OptionScope {
		resolved, err := s.Config()
		if err != nil {
			return err
		}
		if resolved.OptionScope != c.OptionScope {
			return errors.New("the saved login differs; reopen the session before changing levels")
		}
		for _, field := range fields {
			switch field {
			case "reasoning_effort":
				resolved.Effort = c.Effort
			case "service_tier":
				if err := resolved.SetSpeed(c.Speed()); err != nil {
					return err
				}
			case "context_window":
				resolved.SetWindowTokens(c.Window)
			default:
				return errors.New("unknown session setting")
			}
		}
		return s.SaveConfig(resolved)
	}
	for _, field := range fields {
		switch field {
		case "reasoning_effort":
			saved[field] = c.Effort
		case "service_tier":
			saved[field] = c.Tier
			// Mirror SetSpeed so switching away and back keeps the session's tier.
			models, key := saved.Get("model_options"), c.OptionKey()
			c.ModelOptions = models
			if c.Options()[field] != nil {
				models[key] = models.Get(key).With(Event{field: c.Tier})
				if config.IsScopedOption(key) {
					saved["session_tiers"] = saved.Get("session_tiers").With(Event{key: c.Tier})
				}
			} else if defaults := saved.Get("model_defaults"); defaults != nil {
				defaults[field] = c.Tier
			}
		case "context_window":
			saved[field] = c.Window
			models, key := saved.Get("model_options"), c.OptionKey()
			opts := models.Get(key).With(Event{field: c.Window})
			saved["model_options"] = models.With(Event{key: opts})
		default:
			return errors.New("unknown session setting")
		}
	}
	return files.WriteJSON(path, saved)
}
