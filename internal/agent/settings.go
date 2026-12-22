package agent

import (
	"cmp"
	"errors"
	"fmt"

	"gohand/internal/config"
)

// Settings contains only the choices made in the terminal. Model identifies
// the target even when we're not switching: never apply a paid tier intended
// for a different model if an earlier switch failed.
type Settings struct {
	Model                 string
	Switch                *config.Config
	Effort, Speed, Window string
}

// QueueSettings replaces earlier choices for the same control. The returned
// snapshot identifies this edit even if the worker has already taken a batch.
func (a *Agent) QueueSettings(next Settings) *Settings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	if prev := a.settings; prev != nil && next.Switch == nil && next.Model == prev.Model {
		next.Switch = prev.Switch
		next.Effort = cmp.Or(next.Effort, prev.Effort)
		next.Speed = cmp.Or(next.Speed, prev.Speed)
		next.Window = cmp.Or(next.Window, prev.Window)
	}
	a.settings = &next
	return &next
}

func (a *Agent) takeSettings() *Settings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	s := a.settings
	a.settings = nil
	return s
}

// The worker owns the session lock. Don't reload the transcript here: it
// may already contain new input and tool results not yet written to disk.
func (a *Agent) applySettings(s *Settings) error {
	c := a.Config
	if s.Switch != nil {
		// Use the resolved model selection, including any pending preferences
		// it inherited. Re-resolving against the old defaults can silently
		// restore a paid tier that the person just turned off.
		c = *s.Switch
		c.RefreshWindow()
	} else if c.Model != s.Model {
		return fmt.Errorf("cannot apply settings for %s to %s", s.Model, c.Model)
	}
	var fields []string
	if s.Effort != "" {
		if err := c.SetEffort(s.Effort); err != nil {
			return err
		}
		fields = append(fields, "reasoning_effort")
	}
	if s.Speed != "" {
		if err := c.SetSpeed(s.Speed); err != nil {
			return err
		}
		fields = append(fields, "service_tier")
	}
	var windowErr error
	if s.Window != "" {
		next := c
		if err := next.SetWindow(s.Window); err != nil {
			return err
		}
		// Check the final budget on a switch. For an existing model, a
		// rejected shrink shouldn't discard an independent effort or speed.
		if s.Switch == nil {
			windowErr = a.checkWindow(c.Window, next)
		}
		if windowErr == nil {
			c = next
			fields = append(fields, "context_window")
		}
	}
	if s.Switch != nil {
		return a.update(c)
	}
	if len(fields) > 0 {
		if err := a.Session.SaveLevelsLocked(c, fields...); err != nil {
			return errors.Join(windowErr, fmt.Errorf("could not save session setting: %w", err))
		}
		a.Config = c
	}
	return windowErr
}

func (a *Agent) applyPendingSettings() {
	if s := a.takeSettings(); s != nil {
		err := a.applySettings(s)
		a.notify("settings", Item{"change": s, "config": a.Config, "error": err})
	}
}

// FinishSettings handles edits after the last request, including edits made
// while a completion was already on its way to the terminal.
func (a *Agent) FinishSettings() error {
	s := a.takeSettings()
	if s == nil {
		return nil
	}
	return a.withWriter(func() error { return a.applySettings(s) })
}
