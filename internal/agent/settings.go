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
	Preview config.Config
	base    config.Config
	byModel map[string]Settings
}

// Merge and preview the same immutable batch. Once the worker takes it,
// later edits start from the displayed configuration, not the pre-switch
// defaults, even if its acknowledgement hasn't reached the terminal yet.
func (a *Agent) QueueSettings(base config.Config, next Settings) (*PendingSettings, error) {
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
	batch := &PendingSettings{Settings: next, byModel: changes}
	pending, err := batch.previewFrom(base)
	if err != nil {
		return nil, err
	}
	a.settings = pending
	return pending, nil
}

func (p PendingSettings) previewFrom(base config.Config) (*PendingSettings, error) {
	preview := base
	if err := p.byModel[base.Model].configure(&preview); err != nil {
		return nil, err
	}
	if p.Model != base.Model {
		if !p.Switch {
			return nil, fmt.Errorf("cannot apply settings for %s to %s", p.Model, base.Model)
		}
		if err := preview.SetModel(p.Model); err != nil {
			return nil, err
		}
		if err := p.configure(&preview); err != nil {
			return nil, err
		}
	}
	p.base, p.Preview = base, preview
	return &p, nil
}

// An old rejection must never rebase an edit across an intervening model
// switch. Only the worker result immediately preceding a queued batch may
// correct it. Both identities are checked under the same lock as takeSettings.
func (a *Agent) RebasePending(result SettingsResult, pending *PendingSettings) *PendingSettings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	if a.latestTaken != result.Change || a.settings != pending {
		return pending
	}
	a.settings, _ = pending.previewFrom(result.Config) // discard edits for a rejected model
	return a.settings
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
	if s != nil {
		a.latestTaken = s
		a.settings = nil
	}
	return s
}

// Level-only saves skip history. Promoting a temporary model, however,
// must use the same fresh transcript and writer lock as an explicit switch.
func (a *Agent) TemporaryModel() bool { return a.resumeFrom != "" }

func (a *Agent) SaveLevel(c config.Config, field string) error {
	lock, err := a.Session.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return a.Session.SaveLevelsLocked(c, field)
}

func (a *Agent) saveLevelsLocked(c config.Config, selectModel bool, fields ...string) error {
	if !selectModel && a.resumeFrom == "" {
		return a.Session.SaveLevelsLocked(c, fields...)
	}
	// Rebuild the selection on disk defaults. Runtime defaults may include
	// a temporary --speed or --effort that must not survive a restart.
	saved, err := a.Session.Config()
	if err != nil {
		return err
	}
	if saved.Provider != c.Provider || saved.Base != c.Base || !selectModel && saved.Model != a.resumeFrom {
		return errors.New("the saved model or provider differs; reopen the session before changing levels")
	}
	previous := saved
	if saved.Model != c.Model {
		if err := saved.SetModel(c.Model); err != nil {
			return err
		}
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
	if err := a.checkWindow(previous, saved); err != nil {
		return err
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
				err = a.checkWindow(a.Config, next)
			}
			if err != nil {
				r.Err = errors.Join(r.Err, err)
				s.Window = ""
			}
		}
		err := a.applyEdit(s, p.Preview)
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

func (a *Agent) applyEdit(s Settings, preview config.Config) error {
	c := a.Config
	if c.Model != s.Model {
		if !s.Switch {
			return fmt.Errorf("cannot apply settings for %s to %s", s.Model, c.Model)
		}
		if err := c.SetModel(s.Model); err != nil {
			return err
		}
		// A rejected window on the old model can remove the model options
		// that supplied the preview's default effort. Keep the shown value
		// instead of silently inheriting a different level from the old model.
		if s.Effort == "" && c.Effort != preview.Effort && preview.Model == s.Model {
			s.Effort = preview.Effort
		}
	}
	if err := s.configure(&c); err != nil {
		return err
	}
	// Never silently inherit a different paid tier from a failed batch,
	// even when the new batch only changes effort or context.
	if c.Model == preview.Model && c.Speed() != preview.Speed() {
		return fmt.Errorf("speed changed for %s; check the current tier and try again", c.Model)
	}
	if s.Switch {
		if err := a.checkUpdate(c); err != nil {
			return err
		}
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
	if len(fields) > 0 || s.Switch {
		if err := a.saveLevelsLocked(c, s.Switch, fields...); err != nil {
			return fmt.Errorf("could not save session setting: %w", err)
		}
		if c.Model != a.Config.Model {
			a.Client.Close()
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
			a.rejected = true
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
