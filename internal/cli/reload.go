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
	// Defaults for new sessions must not redirect an existing conversation
	// or change its wallet, model or paid speed.
	old := u.c
	c, err := config.New(old.Dir, true, settings, Item{"provider": old.Provider, "api_base": old.Base, "auth": old.Auth, "api_key_env": old.KeyEnv, "model": old.Model})
	if err != nil {
		return err
	}
	c.ProviderAuth, c.SessionTiers = old.ProviderAuth, old.SessionTiers
	c.Effort, c.Tier = old.Effort, old.Tier
	c.KeepSpeedOverride(old)
	trusted, _ := config.Trust(settings, c.Dir)
	c.Project = old.Project && trusted
	servers, err := mcp.Load(c.Dir, c.Project)
	if err != nil {
		return err
	}
	block, err := config.ContextBlock(c, mcp.NamesNote(servers.Names()))
	if err != nil {
		return err
	}
	if err := u.a.Reload(c, block); err != nil {
		return err
	}
	u.opts.settings = settings
	u.useModel(c)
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
	u.say("Reloaded instructions, skills, MCP and settings. Kept this session’s model, login, effort and speed.")
	return nil
}
