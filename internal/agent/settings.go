package agent

import (
	"cmp"
	"errors"
	"fmt"
	"maps"

	"gohand/internal/config"
)

// Settings is one explicit edit, scoped to the model shown in the picker.
type Settings struct {
	Model                 string
	Switch                bool
	Effort, Speed, Window string
}

// Keep the active model's edits independent of a proposed switch. A rejected
// switch must neither undo those edits nor send its paid tier to another model.
type PendingSettings struct {
	Settings
	base    config.Config
	byModel map[string]Settings
}

// QueueSettings publishes a new immutable snapshot. The UI can match a
// completion to its preview even after the worker has taken the batch.
func (a *Agent) QueueSettings(base config.Config, next Settings) *PendingSettings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	changes := make(map[string]Settings)
	if prev := a.settings; prev != nil {
		base = prev.base
		changes = maps.Clone(prev.byModel)
		prior := changes[next.Model]
		next.Switch = next.Switch || prior.Switch
		next.Effort = cmp.Or(next.Effort, prior.Effort)
		next.Speed = cmp.Or(next.Speed, prior.Speed)
		next.Window = cmp.Or(next.Window, prior.Window)
	}
	changes[next.Model] = next
	a.settings = &PendingSettings{Settings: next, base: base, byModel: changes}
	return a.settings
}

// PreviewModel starts from the active model, not an intermediate preview.
// Switching back must show the same choices the worker will apply.
func (p *PendingSettings) PreviewModel(model string) (config.Config, error) {
	c := p.base
	if s, ok := p.byModel[c.Model]; ok {
		if err := s.configure(&c); err != nil {
			return c, err
		}
	}
	if model == c.Model {
		return c, nil
	}
	if err := c.SetModel(model); err != nil {
		return c, err
	}
	err := p.byModel[model].configure(&c)
	return c, err
}

func (s Settings) configure(c *config.Config) error {
	if s.Effort != "" {
		if err := c.SetEffort(s.Effort); err != nil {
			return err
		}
	}
	if s.Speed != "" {
		if err := c.SetSpeed(s.Speed); err != nil {
			return err
		}
	}
	if s.Window != "" {
		return c.SetWindow(s.Window)
	}
	return nil
}

func (a *Agent) takeSettings() *PendingSettings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	s := a.settings
	a.settings = nil
	return s
}

// SaveLevel is the idle fast path. Like the running worker, patch only
// explicit choices without loading the transcript or session history.
func (a *Agent) SaveLevel(c config.Config, field string) error {
	lock, err := a.Session.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return a.saveLevelsLocked(c, field)
}

func (a *Agent) saveLevelsLocked(c config.Config, fields ...string) error {
	if a.resumeFrom == "" {
		return a.Session.SaveLevelsLocked(c, fields...)
	}
	// A level is specific to the resumed model. On the first explicit edit,
	// save that model with the edit, not unrelated temporary startup flags.
	saved, err := a.Session.Config()
	if err != nil {
		return err
	}
	if saved.Model != a.resumeFrom || saved.Provider != c.Provider || saved.Base != c.Base {
		return errors.New("the saved model or provider differs; reopen the session before changing levels")
	}
	if err := saved.SetModel(c.Model); err != nil {
		return err
	}
	for _, field := range fields {
		switch field {
		case "service_tier":
			err = saved.SetSpeed(c.Speed())
		case "context_window":
			err = saved.SetWindow(c.WindowName())
		case "reasoning_effort":
			saved.Effort = c.Effort
		default:
			return errors.New("unknown session setting")
		}
		if err != nil {
			return err
		}
	}
	if err := a.Session.SaveConfig(saved); err != nil {
		return err
	}
	a.resumeFrom = ""
	return nil
}

// SettingsResult reports which preferences actually committed. The UI saves
// personal window preferences only for accepted presets, on their own models.
type SettingsResult struct {
	Change        *PendingSettings
	Config        config.Config
	Windows       []config.Config
	ModelSelected bool
	Err           error
}

// The worker owns the session lock. Don't reload the transcript here: it
// may already contain new input and tool results not yet written to disk.
func (a *Agent) applySettings(p *PendingSettings) SettingsResult {
	r := SettingsResult{Change: p}
	apply := func(s Settings) bool {
		// Validate a shrink separately. Never let it roll back an independent
		// speed downgrade, even if the user reselected the current model.
		if s.Model == a.Config.Model && s.Window != "" {
			next := a.Config
			err := next.SetWindow(s.Window)
			if err == nil {
				err = a.checkWindow(a.Config.Window, next)
			}
			if err != nil {
				r.Err = errors.Join(r.Err, err)
				s.Window = ""
			}
		}
		err := a.applyEdit(s)
		r.Err = errors.Join(r.Err, err)
		if err == nil && s.Window != "" {
			r.Windows = append(r.Windows, a.Config)
		}
		return err == nil
	}
	if p.Model != a.Config.Model {
		if current, ok := p.byModel[a.Config.Model]; ok {
			apply(current)
		}
	}
	accepted := apply(p.Settings)
	r.ModelSelected = accepted && p.Switch
	r.Config = a.Config
	return r
}

func (a *Agent) applyEdit(s Settings) error {
	c := a.Config
	if c.Model != s.Model {
		if !s.Switch {
			return fmt.Errorf("cannot apply settings for %s to %s", s.Model, c.Model)
		}
		if err := c.SetModel(s.Model); err != nil {
			return err
		}
		if err := s.configure(&c); err != nil {
			return err
		}
		return a.update(c)
	}
	if err := s.configure(&c); err != nil {
		return err
	}
	var fields []string
	if s.Window != "" {
		fields = append(fields, "context_window")
	}
	if s.Effort != "" {
		fields = append(fields, "reasoning_effort")
	}
	if s.Speed != "" {
		fields = append(fields, "service_tier")
	}
	// Explicitly reselecting a temporary --model makes it permanent even
	// without another edit. Don't persist unrelated startup flags.
	if len(fields) > 0 || s.Switch && a.resumeFrom != "" {
		if err := a.saveLevelsLocked(c, fields...); err != nil {
			return fmt.Errorf("could not save session setting: %w", err)
		}
		a.Config = c
	}
	return nil
}

func (a *Agent) applyPendingSettings() {
	if s := a.takeSettings(); s != nil {
		r := a.applySettings(s)
		if r.Err != nil {
			a.inboxMu.Lock()
			a.rejected = s
			a.inboxMu.Unlock()
		}
		a.notify("settings", Item{"result": r})
	}
}

// FinishSettings handles edits after the last request, including edits made
// while a completion was already on its way to the terminal.
func (a *Agent) FinishSettings() SettingsResult {
	s := a.takeSettings()
	var r SettingsResult
	if s != nil {
		if err := a.withWriter(func() error {
			r = a.applySettings(s)
			return nil
		}); err != nil {
			r = SettingsResult{Change: s, Config: a.Config, Err: err}
		}
	}
	return r
}
