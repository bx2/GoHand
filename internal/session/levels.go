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
	for _, field := range fields {
		switch field {
		case "reasoning_effort":
			saved[field] = c.Effort
		case "service_tier":
			saved[field] = c.Tier
			// Mirror SetSpeed so switching away and back keeps the session's tier.
			if opt := saved.Get("model_options").Get(c.Model); opt[field] != nil {
				opt[field] = c.Tier
			} else if defaults := saved.Get("model_defaults"); defaults != nil {
				defaults[field] = c.Tier
			}
		case "context_window":
			saved[field] = c.Window
			models := saved.Get("model_options")
			opts := models.Get(c.Model).With(Event{field: c.Window})
			saved["model_options"] = models.With(Event{c.Model: opts})
		default:
			return errors.New("unknown session setting")
		}
	}
	return files.WriteJSON(path, saved)
}
