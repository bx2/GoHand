package cli

import (
	"fmt"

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

// The idle UI owns both configs. Paint immediately while the session saves
// the selection, and settle the write before another key can start a turn.
func (u *app) changeLevel(next config.Config, field string) {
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
