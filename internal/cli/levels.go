package cli

import (
	"fmt"

	"gohand/internal/agent"
	"gohand/internal/config"
)

func (u *app) setEffort(e string) {
	c := u.c
	if err := c.SetOfferedEffort(e, u.efforts); err != nil {
		u.error(err)
		return
	}
	u.changeLevel(c, "reasoning_effort")
}

// Preview only on the UI. The worker applies deltas to its own configuration
// so catalog updates and unrelated settings survive while a request runs.
func (u *app) queueSettings(next config.Config, change agent.Settings) {
	change.Model = next.Model
	u.pendingSettings = u.a.QueueSettings(change)
	if change.Switch != nil {
		u.useModel(next)
	} else {
		u.c = next
	}
	u.flash = ""
}

func (u *app) settingsApplied(change *agent.Settings, c config.Config, err error) {
	// An older acknowledgement must not erase a newer preview.
	if u.pendingSettings == change {
		u.pendingSettings = nil
		if u.c.Model == c.Model {
			u.c = c
		} else {
			u.useModel(c)
		}
	}
	if err != nil {
		u.flash = ""
		u.error(err)
		return
	}
	if change.Switch != nil {
		u.saveDefaultModel(c)
	}
	if change.Window != "" {
		u.error(c.SaveWindow(u.opts.settings))
	}
}

func (u *app) changeLevel(next config.Config, field string) {
	if u.busy() {
		if field == "reasoning_effort" {
			u.queueSettings(next, agent.Settings{Effort: next.Effort})
		} else {
			u.queueSettings(next, agent.Settings{Speed: next.Speed()})
		}
		return
	}
	// The idle UI owns both configs. Paint immediately while the session saves
	// the selection, and settle the write before another key can start a turn.
	previous, s := u.c, u.s
	u.c, u.a.Config = next, next
	done := make(chan error, 1)
	go func() { done <- s.SaveLevel(next, field) }()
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
