package agent

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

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
	origin  string // model shown at the start of this batch; never retarget an edit
	byModel map[string]Settings
}

// Merge and preview the same immutable batch. Scope edits to the model
// the user saw, but inherit defaults from the newest committed configuration
// even if the terminal hasn't processed the worker's result yet.
func (a *Agent) QueueSettings(base config.Config, next Settings) (*PendingSettings, error) {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	origin := base.Model
	// Keep one immutable selection until the worker takes it. A new model
	// or speed can use the latest committed defaults; unrelated edits must
	// not reprice a selection that was made while a save was in flight.
	useCommitted := a.settings == nil || next.Switch || next.Speed != ""
	changes := make(map[string]Settings)
	if prev := a.settings; prev != nil {
		base, origin = prev.base, prev.origin
		changes = maps.Clone(prev.byModel)
		prior := changes[next.Model]
		next.Switch = next.Switch || prior.Switch
		next.Effort = cmp.Or(next.Effort, prior.Effort)
		next.Speed = cmp.Or(next.Speed, prior.Speed)
		next.Window = cmp.Or(next.Window, prior.Window)
	}
	changes[next.Model] = next
	batch := PendingSettings{Settings: next, origin: origin, byModel: changes}
	visible := base
	if useCommitted && a.committed != nil {
		base = *a.committed
	}
	pending, err := batch.previewFrom(base)
	if err != nil {
		return nil, err
	}
	// The worker may already have rejected a downgrade while the terminal
	// still shows it. Don't let a switch confirm the unseen replacement tier.
	if useCommitted && a.committed != nil && a.rejected && next.Switch && next.Speed == "" {
		shown, err := batch.previewFrom(visible)
		if err != nil || shown.Preview.Tier != pending.Preview.Tier {
			return nil, fmt.Errorf("speed changed for %s; check the current tier and try again", next.Model)
		}
	}
	a.settings = pending
	return pending, nil
}

// Only the starting model and final selection participate in a batch. A
// rejected switch can leave the worker on an intermediate model instead.
// Don't revive its superseded choices, except an explicit price reduction
// on the model that will keep running if the new switch also fails.
func (p *PendingSettings) beforeSwitch(c config.Config) (Settings, bool) {
	s, ok := p.byModel[c.Model]
	if !ok || p.Model == c.Model {
		return Settings{}, false
	}
	if p.origin == c.Model {
		return s, true
	}
	// Standard is an explicit wire choice, not an omitted tier: the
	// provider's project default can itself be Fast.
	tiers := c.Speeds()
	if i := slices.Index(tiers, s.Speed); s.Speed == "standard" || (i >= 0 && i < slices.Index(tiers, c.Speed())) {
		return Settings{Model: c.Model, Speed: s.Speed}, true
	}
	return Settings{}, false
}

var errSettingsLoginChanged = errors.New("the login changed; reopen the session before changing levels")

// SetModel resolves automatic auth again. A switch must stay on the same
// login each time it's rebuilt, from the preview through the disk write.
func setSettingsModel(c *config.Config, model string) error {
	scope := c.OptionScope
	if err := c.SetModel(model); err != nil {
		return err
	}
	if c.OptionScope != scope {
		return errSettingsLoginChanged
	}
	return nil
}

func (p PendingSettings) previewFrom(base config.Config) (*PendingSettings, error) {
	preview := base
	if current, ok := p.beforeSwitch(base); ok {
		if err := current.configure(&preview); err != nil {
			return nil, err
		}
	}
	if p.Model != base.Model {
		if !p.Switch {
			return nil, fmt.Errorf("cannot apply settings for %s to %s", p.Model, base.Model)
		}
		if err := setSettingsModel(&preview, p.Model); err != nil {
			return nil, err
		}
	}
	if err := p.configure(&preview); err != nil {
		return nil, err
	}
	p.base, p.Preview = base, preview
	return &p, nil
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
	// Reselecting a model skips SetModel to preserve its active levels.
	// Still pick up a newly discovered window unless explicitly configured.
	if s.Switch {
		c.RefreshWindow()
	}
	return nil
}

func (a *Agent) takeSettings() *PendingSettings {
	a.inboxMu.Lock()
	defer a.inboxMu.Unlock()
	s := a.settings
	if s != nil {
		a.committed = nil
		a.settings = nil
	}
	return s
}

// Level-only saves skip history. Promoting a temporary model, however,
// must use the same fresh transcript and writer lock as an explicit switch.
func (a *Agent) TemporaryModel() bool { return a.resumeFrom != "" }

func (a *Agent) saveLevelsLocked(c config.Config, selectModel bool, fields ...string) error {
	patch := !selectModel && a.resumeFrom == ""
	if patch && !slices.Contains(fields, "context_window") {
		return a.Session.SaveLevelsLocked(c, fields...)
	}
	// Rebuild the selection on disk defaults. Runtime defaults may include
	// a temporary --speed or --effort that must not survive a restart.
	saved, err := a.Session.Config()
	if err != nil {
		return err
	}
	if saved.Provider != c.Provider || saved.Base != c.Base || !selectModel && saved.Model != cmp.Or(a.resumeFrom, c.Model) {
		return errors.New("the saved model or provider differs; reopen the session before changing levels")
	}
	if err := c.CheckScope(); err != nil {
		return err
	}
	if saved.Auth != c.Auth || saved.KeyEnv != c.KeyEnv || saved.OptionScope != c.OptionScope {
		return errors.New("the saved login differs; reopen the session before changing levels")
	}
	previous := saved
	if saved.Model != c.Model {
		if err := setSettingsModel(&saved, c.Model); err != nil {
			return err
		}
	}
	// Promoting a temporary --model is also a switch, even when the
	// running model stays put. Validate and save the previewed budget,
	// not a preference another terminal has since set for this model.
	// Reselecting the current model in both places isn't a switch: a
	// rejected window must not be reapplied by the level-only fallback.
	switching := previous.Model != c.Model || a.Config.Model != c.Model
	if switching && saved.Window != c.Window {
		saved.SetWindowTokens(c.Window)
	}
	// Fitting the saved effort to a temporary model can change the next
	// selection's inherited effort, even on a switch back to the disk model.
	if !c.TemporaryEffort() && c.Model != a.Config.Model {
		saved.Effort = c.Effort
	}
	for _, field := range fields {
		switch field {
		case "service_tier":
			err = saved.SetSpeed(c.Speed())
		case "context_window":
			saved.SetWindowTokens(c.Window)
		case "reasoning_effort":
			saved.Effort = c.Effort
		default:
			return errors.New("unknown session setting")
		}
		if err != nil {
			return err
		}
	}
	// Another terminal can change the session's default tier without
	// changing its model. Never transfer an unseen price to a new model.
	if !patch && saved.Tier != c.SaveView().Tier {
		return errors.New("the saved speed differs; reopen the session or explicitly select a speed before switching models")
	}
	if err := a.checkWindow(previous, saved); err != nil {
		return err
	}
	if selectModel {
		// A model choice pins the payer already shown by automatic auth.
		// Check the old binding above before pinning it on disk.
		saved.PinWallet()
	}
	if patch {
		err = a.Session.SaveLevelsLocked(c, fields...)
	} else {
		err = a.Session.SaveConfig(saved)
	}
	if err != nil {
		return err
	}
	a.guardShrink = a.guardShrink || shrinks(previous, saved)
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
	if p.Preview.OptionScope != a.Config.OptionScope {
		r.Config, r.Err = a.Config, errSettingsLoginChanged
		return r
	}
	// The UI may have queued this batch while its predecessor was still
	// validating. Resolve inherited levels against committed settings, not
	// a rejected model's provisional defaults. Preserve the original identity
	// for acknowledgement and the displayed tier for the price check.
	resolved, err := p.previewFrom(a.Config)
	if err != nil {
		r.Config, r.Err = a.Config, err
		return r
	}
	apply := func(s Settings) bool {
		err := a.applyEdit(s, resolved.Preview, p.Preview.Tier)
		// Either the runtime or the saved-session check can reject a
		// reduction. In both cases the write hasn't happened yet. Keep
		// independent edits, but never retry an actual failed write.
		var window *windowError
		if s.Model == a.Config.Model && s.Window != "" && errors.As(err, &window) {
			r.Err = errors.Join(r.Err, window)
			s.Window = ""
			err = a.applyEdit(s, resolved.Preview, p.Preview.Tier)
		}
		r.Err = errors.Join(r.Err, err)
		if err == nil && s.Window != "" {
			r.Windows = append(r.Windows, a.Config)
		}
		return err == nil
	}
	if current, ok := p.beforeSwitch(a.Config); ok {
		apply(current)
	}
	accepted := apply(p.Settings)
	r.ModelSelected = accepted && p.Switch
	r.Config = a.Config
	return r
}

func (a *Agent) applyEdit(s Settings, resolved config.Config, shownTier string) error {
	c := a.Config
	if c.Model != s.Model {
		if !s.Switch {
			return fmt.Errorf("cannot apply settings for %s to %s", s.Model, c.Model)
		}
		if err := setSettingsModel(&c, s.Model); err != nil {
			return err
		}
	}
	// A rejected window earlier in this same batch can remove the model
	// options that supplied the selected model's default effort.
	if s.Switch && s.Model == resolved.Model && s.Effort == "" && c.Effort != resolved.Effort {
		s.Effort = resolved.Effort
	}
	if err := s.configure(&c); err != nil {
		return err
	}
	// Never silently inherit a different paid tier from a failed batch,
	// even when the new batch only changes effort or context.
	if c.Model == resolved.Model && c.Tier != shownTier {
		return fmt.Errorf("speed changed for %s; check the current tier and try again", c.Model)
	}
	if s.Switch {
		if err := a.checkUpdate(c, false); err != nil {
			return err
		}
	} else if s.Window != "" {
		if err := a.checkWindow(a.Config, c); err != nil {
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
		if s.Switch {
			c.PinWallet()
		}
		if c.Model != a.Config.Model {
			a.Client.Close()
		}
		// Guard from the first accepted reduction, not just the end of
		// the batch: its next edit can change the model and token estimate.
		a.guardShrink = a.guardShrink || shrinks(a.Config, c)
		a.Config = c
	}
	return nil
}

// A save can overlap another selection, including before a summary request.
func (a *Agent) applyPendingSettings() {
	for s := a.takeSettings(); s != nil; s = a.takeSettings() {
		r := a.applySettings(s)
		a.inboxMu.Lock()
		a.committed = &r.Config
		a.rejected = a.rejected || r.Err != nil
		a.inboxMu.Unlock()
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
