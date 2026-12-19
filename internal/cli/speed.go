package cli

import "slices"

func (u *app) speedPicker() {
	levels := u.c.Speeds()
	if len(levels) == 0 {
		u.show("Speed control is unavailable for " + u.c.Model)
		return
	}
	rows := choices(levels)
	at := slices.Index(levels, u.c.Speed())
	if at >= 0 {
		rows[at].Hint = "current"
	}
	u.choose("Speed", "Faster speeds cost more.", rows, at, func(i int, _ string) {
		if i >= 0 {
			u.setSpeed(levels[i])
		}
	})
	u.panel.Speed = true
}

func (u *app) speed(step int) {
	if u.busy() {
		u.show("Change speed once the model is done")
		return
	}
	levels := u.c.Speeds()
	at := slices.Index(levels, u.c.Speed())
	switch {
	case len(levels) == 0:
		u.show("Speed control is unavailable for " + u.c.Model)
	case at < 0:
		u.show("Choose a supported speed with /speed")
	case at+step < 0:
		u.show("Already at minimum speed")
	case at+step >= len(levels):
		u.show("Already at maximum speed for this model")
	default:
		u.setSpeed(levels[at+step])
	}
}

func (u *app) setSpeed(speed string) {
	c := u.c
	if err := c.SetSpeed(speed); err != nil {
		u.error(err)
		return
	}
	if err := u.a.Update(c); err != nil {
		u.error(err)
		return
	}
	u.c = c
	if err := c.SaveSpeed(u.opts.settings); err != nil {
		u.error(err)
		return
	}
	if u.opts.flags["speed"] != nil {
		u.opts.flags["speed"] = speed
	}
	u.flash = ""
}
