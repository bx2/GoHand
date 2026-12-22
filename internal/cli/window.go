package cli

import (
	"fmt"
	"slices"

	"gohand/internal/agent"
	"gohand/internal/config"
)

func (u *app) windowPicker() {
	levels := u.c.Windows()
	if len(levels) == 0 {
		u.show("Context window presets are unavailable for " + u.c.Model)
		return
	}
	rows := make([]choice, len(levels))
	at := 0
	for i, p := range levels {
		rows[i] = choice{Label: p.Name, Hint: fmt.Sprintf("%dK tokens", p.Tokens/1000)}
		if p.Tokens == u.c.Window {
			at = i
			rows[i].Hint += " · current"
		}
	}
	subtitle := "Longer context can cost more. Account limits still apply."
	if u.c.WindowName() == "custom" && u.c.Window > 0 {
		subtitle = "Current: " + count(u.c.Window) + ". " + subtitle
	}
	u.chooseLevel("Context window", subtitle, rows, at, func(i int, _ string) {
		if i >= 0 {
			u.setWindow(levels[i].Name)
		}
	})
	u.panel.Window = true
}

func (u *app) window(step int) {
	levels := u.c.Windows()
	if len(levels) == 0 {
		u.show("Context window presets are unavailable for " + u.c.Model)
		return
	}
	// Navigate from the default while discovery is pending, without
	// changing the actual budget until a preset is selected.
	current := u.c.Window
	if current == 0 {
		current = levels[0].Tokens
	}
	// A manually configured window can sit between presets.
	at, found := slices.BinarySearchFunc(levels, current, func(p config.WindowPreset, n int) int { return p.Tokens - n })
	if step < 0 || found {
		at += step
	}
	switch {
	case at < 0:
		u.show("Already at minimum context window for this model")
	case at >= len(levels):
		u.show("Already at maximum context window for this model")
	default:
		u.setWindow(levels[at].Name)
	}
}

func (u *app) setWindow(name string) {
	c := u.c
	if err := c.SetWindow(name); err != nil {
		u.error(err)
		return
	}
	if u.busy() {
		u.queueSettings(c, agent.Settings{Window: name})
		return
	}
	if err := u.a.Update(c); err != nil {
		u.flash = ""
		u.error(err)
		return
	}
	u.c = c
	if err := c.SaveWindow(u.opts.settings); err != nil {
		u.error(err)
		return
	}
	u.flash = "" // The footer shows the new size immediately.
}
