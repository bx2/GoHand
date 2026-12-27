package cli

import (
	"gohand/internal/config"
	"gohand/internal/mcp"
)

func (u *app) reloadSession() error {
	settings, err := config.Load()
	if err != nil {
		return err
	}
	c, err := u.c.ReloadPolicy(settings)
	if err != nil {
		return err
	}
	servers, err := mcp.Load(c.Dir, c.Project)
	if err != nil {
		return err
	}
	block, err := config.ContextBlock(c, mcp.NamesNote(servers.Names()))
	if err != nil {
		return err
	}
	if err := u.a.Reload(settings, block); err != nil {
		return err
	}
	u.opts.settings = settings
	u.useModel(u.a.Config)
	u.s, u.estimate = u.a.Session, u.a.Estimate
	u.editor.Vim, u.editor.Normal = settings["editor_mode"] == "vim", false
	if on := settings["mouse"] != false; on != u.screen.Mouse {
		u.screen.SetMouse(on)
	}
	u.appearance()
	u.resetMenu()
	if settings.Bool("trace_requests") {
		u.a.EnableTracing()
	} else {
		u.a.Client.Trace = nil
	}
	u.say("Reloaded instructions, skills, MCP and settings. Kept this session’s model settings and login.")
	return nil
}
