package cli

import (
	"fmt"

	"gohand/internal/agent"
	"gohand/internal/config"
)

// A picker hides the footer. Don't let Enter accept a selection after a
// rollback, even when only the inherited price changed, or send the draft.
func (u *app) chooseLevel(title, sub string, choices []choice, index int, done func(int, string)) {
	c := u.c
	u.choose(title, sub, choices, index, func(i int, value string) {
		if i >= 0 && (c.Model != u.c.Model || c.Provider != u.c.Provider || c.Base != u.c.Base || c.OptionScope != u.c.OptionScope) {
			u.show("Model changed · reopen the picker")
			return
		}
		if i >= 0 && (u.levelRollback || c.Tier != u.c.Tier) {
			u.show("Settings changed · reopen the picker")
			return
		}
		done(i, value)
	})
}

func (u *app) setEffort(e string) {
	c := u.c
	if err := c.SetOfferedEffort(e, u.efforts); err != nil {
		u.levelError(err)
		return
	}
	u.changeLevel(c, "reasoning_effort")
}

func (u *app) queueSettings(change agent.Settings) {
	if !change.Switch {
		change.Model = u.c.Model
	}
	pending, err := u.a.QueueSettings(u.c, change)
	if err != nil {
		u.levelError(err)
		return
	}
	// An unrelated shortcut can pick up a rollback before its notification.
	// Don't accept Enter in the same terminal read at the restored price.
	if !change.Switch && change.Speed == "" && u.c.Tier != pending.Preview.Tier {
		u.levelRollback = true
	}
	u.pendingSettings = pending
	if change.Switch {
		u.useModel(pending.Preview)
	} else {
		u.c = pending.Preview
	}
	u.flash = ""
	// A picker may outlive the turn. Use the same validation and save only
	// explicit edits regardless of when the user confirms the selection.
	if !u.busy() {
		u.settingsApplied(u.a.FinishSettings())
	}
}

func (u *app) settingsApplied(r agent.SettingsResult) {
	change, c := r.Change, r.Config
	// Notifications report a completed selection, never rewrite a newer one.
	if u.pendingSettings == change {
		u.pendingSettings = nil
		if u.c.Model == c.Model {
			u.c = c
		} else {
			u.useModel(c)
		}
		u.a.AcknowledgeSettings(r.Err != nil)
	}
	for _, window := range r.Windows {
		u.error(window.SaveWindow(u.opts.settings))
	}
	if r.Err != nil {
		u.levelError(r.Err)
	}
	if r.ModelSelected && u.pendingSettings == nil && r.Err == nil {
		u.showModel(c)
	}
}

func (u *app) changeLevel(next config.Config, field string) {
	if u.busy() || u.a.TemporaryModel() {
		if field == "reasoning_effort" {
			u.queueSettings(agent.Settings{Effort: next.Effort})
		} else {
			u.queueSettings(agent.Settings{Speed: next.Speed()})
		}
		return
	}
	// The idle UI owns both configs. Paint immediately while the session saves
	// the selection, and settle the write before another key can start a turn.
	previous, a := u.c, u.a
	u.c, u.a.Config = next, next
	done := make(chan error, 1)
	go func() { done <- a.SaveLevel(next, field) }()
	u.levelSave = func() error {
		if err := <-done; err != nil {
			u.c, u.a.Config = previous, previous
			return fmt.Errorf("could not save session setting: %w", err)
		}
		return nil
	}
}

// A rejected edit must be visible before Enter can confirm the old
// selection, whether the save was synchronous or finished after painting.
func (u *app) levelError(err error) {
	u.levelRollback = true
	u.flash = ""
	u.error(err)
}

// Only clear a rollback that was just painted. Settling the preview can
// cause another rollback before the next terminal read.
func (u *app) afterLevelPaint() bool {
	if u.draftVisible() {
		u.levelRollback = false
	}
	return u.finishLevelSave()
}

// Return true if a failed save needs another frame.
func (u *app) finishLevelSave() bool {
	if u.levelSave == nil {
		return false
	}
	save := u.levelSave
	u.levelSave = nil
	if err := save(); err != nil {
		u.levelError(err)
		return true
	}
	return false
}
