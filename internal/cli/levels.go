package cli

import (
	"fmt"

	"gohand/internal/agent"
	"gohand/internal/config"
)

// A pending model switch can fail while a picker is open. Consume Enter
// without applying the choice to another model (or sending the draft).
func (u *app) chooseLevel(title, sub string, choices []choice, index int, done func(int, string)) {
	c := u.c
	u.choose(title, sub, choices, index, func(i int, value string) {
		if i >= 0 && (c.Model != u.c.Model || c.Provider != u.c.Provider || c.Base != u.c.Base) {
			u.show("Model changed · reopen the picker")
			return
		}
		done(i, value)
	})
}

func (u *app) setEffort(e string) {
	c := u.c
	if err := c.SetOfferedEffort(e, u.efforts); err != nil {
		u.error(err)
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
		u.error(err)
		return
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
	// An older success must not erase a newer preview. A rejection must
	// remove its effects from that preview before we release queued input.
	if u.pendingSettings == change {
		u.pendingSettings = nil
	} else if r.Err != nil && u.pendingSettings != nil {
		u.pendingSettings = u.a.RebasePending(r, u.pendingSettings)
	}
	if u.pendingSettings == nil {
		if u.c.Model == c.Model {
			u.c = c
		} else {
			u.useModel(c)
		}
		u.a.AcknowledgeSettings(r.Err != nil)
	} else if r.Err != nil {
		u.useModel(u.pendingSettings.Preview)
	}
	for _, window := range r.Windows {
		u.error(window.SaveWindow(u.opts.settings))
	}
	if r.Err != nil {
		u.flash = ""
		u.error(r.Err)
	}
	if r.ModelSelected {
		u.saveDefaultModel(c)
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

// Return true if a failed save needs another frame.
func (u *app) finishLevelSave() bool {
	if u.levelSave == nil {
		return false
	}
	save := u.levelSave
	u.levelSave = nil
	if err := save(); err != nil {
		u.flash = ""
		u.error(err)
		return true
	}
	return false
}
