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
	path := s.File("config.json")
	var saved Event
	if err := files.ReadJSON(path, &saved); err != nil {
		return err
	}
	if config.Provider(saved.String("provider")) != c.Provider || saved.String("api_base") != c.Base || saved.String("model") != c.Model {
		return errors.New("the saved model or provider differs; reopen the session before changing levels")
	}
	switch field {
	case "reasoning_effort":
		saved[field] = c.Effort
	case "service_tier":
		saved[field] = c.Tier
		// Mirror SetSpeed so switching away and back keeps the session's tier.
		models, key := saved.Get("model_options"), c.OptionKey()
		if opt := models.Get(key); opt[field] != nil || models.Get(c.Model)[field] != nil {
			models[key] = opt.With(Event{field: c.Tier})
		} else if defaults := saved.Get("model_defaults"); defaults != nil {
			defaults[field] = c.Tier
		}
	default:
		return errors.New("unknown session setting")
	}
	return files.WriteJSON(path, saved)
}
