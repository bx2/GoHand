package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/mcp"
	"gohand/internal/model"
	"gohand/internal/session"
)

var builtins = []choice{
	{Label: "/copy", Hint: "copy the model's last reply (/copy 2: the one before it; /copy code: a code block in it)"},
	{Label: "/fork", Hint: "copy this conversation into a new session and go on there (also /branch)"},
	{Label: "/context", Hint: "open the model's editable transcript in $EDITOR"},
	{Label: "/compact", Hint: "summarize older messages now and keep recent context (uses model tokens)"},
	{Label: "/trim", Hint: "shorten long older tool results now and keep recent context (no model tokens)"},
	{Label: "/thinking", Hint: "show the model's reasoning summaries (full) or leave them out"},
	{Label: "/export", Hint: "save this session as a web page (or Markdown: /export notes.md)"},
	{Label: "/new", Hint: "start a new session in this directory"},
	{Label: "/rename", Hint: "give this session a title"},
	{Label: "/session", Hint: "session details, model, usage and resume command (also /status)"},
	{Label: "/subagents", Hint: "view, message or stop a background agent"},
	{Label: "/quit", Hint: "leave (Ctrl-D also works)"},
	{Label: "/model", Hint: "switch wallet and model for this session"},
	{Label: "/effort", Hint: "reasoning effort, among those the model takes"},
	{Label: "/speed", Hint: "choose a supported OpenAI speed: standard, fast, or ultrafast"},
	{Label: "/window", Hint: "set a local context budget in tokens or choose a preset"},
	{Label: "/usage", Hint: "tokens, cost, cache reuse and response timing"},
	{Label: "/auth", Hint: "manage your wallets: ChatGPT sign-in and saved API keys"},
	{Label: "/mcp", Hint: "your MCP servers and their tools"},
	{Label: "/skills", Hint: "the skills a new session here is told about"},
	{Label: "/theme", Hint: "dark or light colours, or auto (the terminal's)"},
	{Label: "/vim", Hint: "vim keys in the input, or back to the usual ones"},
	{Label: "/mouse", Hint: "turn mouse capture off (the terminal selects) or back on (wheel scrolls, drag copies)"},
	{Label: "/help", Hint: "commands and keys"},
}

var slashAliases = map[string]string{
	"/status": "/session",
	"/exit":   "/quit",
	"/clear":  "/new",
	"/branch": "/fork",
	"/login":  "", // Retired in favor of /auth.
	"/logout": "",
}

func (u *app) slash(cmd, arg string) bool {
	entered := cmd
	if target, ok := slashAliases[cmd]; ok {
		if target == "" {
			u.show("Use /auth to manage credentials.")
			return true
		}
		cmd = target
	}
	if !slices.ContainsFunc(builtins, func(v choice) bool { return v.Label == cmd }) {
		return false
	}
	if u.busy() && !slices.Contains([]string{"/quit", "/help", "/thinking", "/theme", "/mouse", "/vim", "/copy", "/usage", "/session", "/subagents", "/skills", "/effort", "/speed", "/window", "/model"}, cmd) {
		u.editor.Set(strings.TrimSpace(cmd + " " + arg))
		u.show(cmd + " runs once the model is done; it is back in the input (esc stops the model)")
		return true
	}
	u.push("command", strings.TrimSpace(entered+" "+arg))
	switch cmd {
	case "/quit":
		u.quit()
	case "/help":
		var b strings.Builder
		for i, v := range u.commands {
			if group := map[int]string{0: "Conversation", 10: "Session", 15: "Model", 20: "Setup", len(builtins): "Your commands"}[i]; group != "" {
				fmt.Fprintf(&b, "\n%s\n", group)
			}
			fmt.Fprintf(&b, "%-13s %s\n", v.Label, v.Hint)
		}
		u.say(strings.TrimSpace(b.String()) + "\n? for shortcuts · pgup to scroll")
	case "/new":
		// This terminal may have outlived a change to project trust.
		settings, err := config.Load()
		if err != nil {
			u.error(err)
			return true
		}
		u.opts.settings = settings
		u.opts.dir = u.c.Dir
		u.open(session.Session{}, false, false)
	case "/fork":
		u.open(u.s, true, false)
	case "/rename":
		if arg == "" {
			u.ask("Rename this session", "", u.s.Title, false, u.rename)
		} else {
			u.rename(arg)
		}
	case "/subagents":
		u.pickWorker()
	case "/session", "/usage":
		if cmd == "/session" {
			title := u.s.Title
			if title == "" {
				title = "Untitled"
			}
			u.say(fmt.Sprintf("Session %s · %s\nStarted %s\nWorking directory: %s\nSession directory: %s\nResume: gohand --resume %s",
				u.s.ID, title, u.s.Created.Local().Format("2006-01-02 15:04 MST"), u.c.Dir, u.s.Path, u.s.ID))
			store, _ := auth.Read()
			label := u.c.Model + " · " + u.c.Effort
			if len(u.c.Speeds()) > 0 {
				label += " · speed: " + u.c.Speed()
			}
			u.say(fmt.Sprintf("%s · %s · %s\n%s\n%d skills", u.c.Provider, label, store.Kind(u.c), u.c.Base, len(config.Skills(u.c.Dir, u.c.Project))))
			if list, err := mcp.Load(u.c.Dir, u.c.Project); err == nil && len(list) > 0 {
				u.say("MCP · " + strings.Join(list.Names(), ", "))
			}
		}
		m := u.s.State
		used := count(m.Context)
		if u.estimate > 0 {
			used = "≈" + count(u.estimate)
		}
		if u.c.Window > 0 {
			used += " / " + count(u.c.Window)
			if len(u.c.Windows()) > 0 {
				used += " · " + u.c.WindowName()
			}
		}
		cached := count(m.Cached) + " cached"
		if m.MissingCache {
			cached = "cache total unknown"
		}
		u.say(fmt.Sprintf("%d model calls · %d tool calls · %s in (%s) · %s out · %s\nContext %s", m.Calls, m.Tools, count(m.Input), cached, count(m.Output), u.s.Cost(), used))
		if last := responseLabel(m.LastResponse); last != "" {
			u.say("Last response · " + last)
		}
		if m.Auth == "chatgpt" {
			u.say("ChatGPT plan · " + auth.UsageURL)
		}
	case "/skills":
		u.say(skillText(u.c.Dir, u.c.Project, false))
	case "/thinking", "/theme":
		k := cmd[1:]
		values := []string{"auto", "dark", "light"}
		if k == "thinking" {
			values = []string{"off", "full"}
		}
		set := func(s string) {
			if !slices.Contains(values, s) {
				u.show(cmd + " " + strings.Join(values, " | "))
				return
			}
			u.save(k, s)
			if k == "theme" {
				u.appearance()
			}
			u.show(k + ": " + s)
		}
		if arg != "" {
			set(arg)
		} else {
			u.choose(k, "", choices(values), slices.Index(values, u.opts.settings.String(k)), func(i int, s string) {
				if i >= 0 {
					set(s)
				}
			})
		}
	case "/mouse":
		on := !u.screen.Mouse
		u.screen.SetMouse(on)
		u.save("mouse", on)
		u.show(map[bool]string{true: "Mouse on · wheel scrolls, drag copies", false: "Mouse off · the terminal selects"}[on])
	case "/vim":
		u.editor.Vim = !u.editor.Vim
		u.editor.Normal = false
		k := map[bool]string{true: "vim", false: "emacs"}[u.editor.Vim]
		u.save("editor_mode", k)
		u.show("Input · " + k)
	case "/effort":
		levels := u.efforts
		if arg != "" {
			u.setEffort(arg)
			return true
		}
		if len(levels) == 0 {
			u.show("The reasoning effort of " + u.c.Model + " cannot be set.")
			return true
		}
		rows := choices(levels)
		for i, v := range levels {
			rows[i].Label = effortLabel(v, levels)
			if icon := u.effortIcon(v); icon != "" {
				rows[i].Label = icon + "  " + rows[i].Label
			}
			if v == u.c.Effort {
				rows[i].Hint = "current"
			}
		}
		u.chooseLevel("Reasoning effort", "", rows, slices.Index(levels, u.c.Effort), func(i int, _ string) {
			if i >= 0 {
				u.setEffort(levels[i])
			}
			u.say("Reasoning effort: " + effortLabel(u.c.Effort, levels))
		})
		u.panel.Effort = true
	case "/window":
		if arg != "" {
			u.setWindow(arg)
		} else {
			u.windowPicker()
		}
	case "/speed":
		if arg != "" {
			u.setSpeed(arg)
		} else {
			u.speedPicker()
		}
	case "/model":
		if arg != "" {
			u.setModel(arg)
		} else {
			u.modelPicker()
		}
	case "/context":
		if err := u.s.EditTranscript(u.edit); err != nil {
			u.error(err)
		} else {
			u.say("The model sees the edited context with the next message.")
		}
	case "/compact":
		a := u.a
		u.work("Summarizing earlier messages", func(ctx context.Context) completion {
			err := a.Compact(ctx)
			return func() queueAction { return u.commandResult(err) }
		})
	case "/trim":
		a := u.a
		u.work("Trimming older tool results", func(ctx context.Context) completion {
			err := a.Trim(ctx)
			return func() queueAction { return u.commandResult(err) }
		})
	case "/copy":
		u.copyReply(arg)
	case "/export":
		if arg != "" && !filepath.IsAbs(arg) {
			arg = filepath.Join(u.c.Dir, arg)
		}
		saved := func(path string, err error) {
			if err != nil {
				u.error(err)
			} else {
				u.say("Session saved to " + path)
			}
		}
		path, err := u.s.ExportNew(arg)
		if errors.Is(err, os.ErrExist) {
			u.choose("Replace this file?", text(path), choices([]string{"Cancel", "Replace file"}), 0, func(i int, _ string) {
				if i == 1 {
					saved(u.s.Export(path, ""))
				}
			})
		} else {
			saved(path, err)
		}
	case "/mcp":
		u.mcpTools(arg)
	case "/auth":
		u.auth()
	}
	return true
}

func choices(names []string) []choice {
	rows := make([]choice, len(names))
	for i, s := range names {
		rows[i].Label = s
	}
	return rows
}

func (u *app) rename(s string) {
	if err := u.s.Rename(s); err != nil {
		u.error(err)
		return
	}
	u.a.Session.Title = u.s.Title
	u.show("Renamed · " + u.s.Title)
}

func modelProvider(c config.Config) string {
	switch {
	case c.MatchesEndpoint(Item{"provider": "openai"}):
		return "openai"
	case c.MatchesEndpoint(Item{"provider": "openrouter"}):
		return "openrouter"
	default:
		return "custom"
	}
}

// Keep session policy, but never carry credentials or request overrides to
// another endpoint. Only reuse settings that belong to the destination.
func (u *app) modelEndpoint(provider string) (config.Config, error) {
	c := u.c
	if provider == modelProvider(c) {
		return c, nil
	}
	settings := Item{"model_options": config.ScopedOptions(u.opts.settings.Get("model_options"))}
	endpoint := config.Config{Provider: config.Provider(provider), Base: config.OpenAI}
	if provider == "openrouter" {
		endpoint.Base = config.OpenRouter
	}
	if endpoint.MatchesEndpoint(u.opts.settings) {
		settings = u.opts.settings
	}
	flags := Item{"provider": provider}
	if binding, ok := c.ProviderAuth[provider]; ok {
		flags["auth"], flags["api_key_env"] = binding.Auth, binding.KeyEnv
	}
	// A round trip through another provider must not re-enable a paid
	// model override that /speed standard disabled in this session.
	if provider == "openai" && len(c.SessionTiers) > 0 {
		models := settings.Get("model_options").With(nil)
		for key, tier := range c.SessionTiers {
			models[key] = models.Get(key).With(Item{"service_tier": tier})
		}
		settings = settings.With(Item{"model_options": models})
	}
	dst, err := config.New(c.Dir, true, settings, flags)
	if err != nil {
		return c, err
	}
	dst.KeepSpeedOverride(c)
	dst.ReapplySessionSpeed()
	// Save only official endpoint bindings. A custom endpoint's key must
	// never be reused at the official endpoint of the same API format.
	if current := modelProvider(c); current != "custom" {
		c.ProviderAuth = maps.Clone(c.ProviderAuth)
		if c.ProviderAuth == nil {
			c.ProviderAuth = make(map[string]config.EndpointAuth)
		}
		c.ProviderAuth[current] = config.EndpointAuth{Auth: c.Auth, KeyEnv: c.KeyEnv}
	}
	return c.WithEndpoint(dst), nil
}

// A wallet is a billing choice, not a different transcript format. Keep the
// session's key name even on Codex so switching back uses the same API key.
func openAIWallet(c config.Config, scope string) config.Config {
	c.KeyEnv = c.APIKeyEnv()
	c.OptionScope = scope
	c.Auth = "api_key"
	if scope == "codex" {
		c.Auth = "chatgpt"
	}
	return c
}

func walletName(c config.Config) string {
	if c.OptionScope == "codex" {
		return "codex"
	}
	return modelProvider(c)
}

func (u *app) setModel(value string) {
	u.selectModel(value, !u.busy())
}

// The current-provider picker never authorizes sharing the transcript with
// a new endpoint, even if the worker has finished by the time Enter arrives.
func (u *app) selectModel(value string, allowProviderChange bool) {
	parts := strings.Fields(value)
	if len(parts) == 0 {
		return
	}
	name, wallet := parts[0], ""
	if prefix, id, ok := strings.Cut(name, ":"); ok && (prefix == "openai" || prefix == "openrouter" || prefix == "codex" || prefix == modelProvider(u.c)) {
		name, wallet = id, prefix
	}
	change := agent.Settings{Switch: true, Model: name}
	if len(parts) > 1 {
		change.Effort = parts[1]
	}
	u.chooseModel(change, wallet, allowProviderChange)
}

func (u *app) chooseModel(change agent.Settings, wallet string, allowProviderChange bool) {
	u.modelChoice++
	c := u.c
	// Bare IDs, including catalog rows, always stay on this wallet. A
	// qualified ID may also select the current wallet explicitly.
	if wallet == "" || wallet == walletName(c) && c.CheckScope() == nil && !(wallet == "openai" && c.Auth == "none") {
		if err := c.CheckScope(); err != nil {
			u.levelError(err)
			return
		}
		if wallet != "" || modelProvider(c) == "openai" && (c.Auth == "auto" || c.Auth == "") {
			if err := auth.Problem(c); err != nil {
				u.levelError(err)
				return
			}
		}
		u.queueSettings(change)
		return
	}
	// Never convert the transcript or change who pays during a turn.
	if !allowProviderChange {
		u.levelError(errors.New("Switch wallets or providers between turns. The current wallet is unchanged."))
		u.show("Wallets: between turns")
		return
	}
	provider := wallet
	if wallet == "codex" {
		provider = "openai"
	}
	c, err := u.modelEndpoint(provider)
	if provider == "openai" {
		c = openAIWallet(c, wallet)
	}
	if err == nil {
		err = auth.Problem(c)
	}
	if err == nil {
		err = c.SetModel(change.Model)
	}
	if err == nil && change.Effort != "" {
		err = c.SetEffort(change.Effort)
	}
	if err == nil {
		err = u.a.SelectModel(c)
	}
	if err != nil {
		u.levelError(err)
		return
	}
	u.s = u.a.Session
	u.useModel(c)
	u.signIn = signInLabel(c)
	u.showModel(c)
}

func (u *app) showModel(c config.Config) {
	u.show("Model: " + walletName(c) + ":" + c.Model + " · " + c.Effort)
}

func (u *app) modelWallets(store auth.Store) ([]config.Config, error) {
	c := u.c
	var wallets []config.Config
	for _, provider := range []string{"openai", "openrouter", "custom"} {
		if provider == "custom" && modelProvider(c) != provider {
			continue
		}
		dst, err := u.modelEndpoint(provider)
		if err != nil {
			return nil, err
		}
		switch provider {
		case "openai":
			if store.HasPlan() {
				wallets = append(wallets, openAIWallet(dst, "codex"))
			}
			if store.Key(dst.APIKeyEnv()) != "" {
				wallets = append(wallets, openAIWallet(dst, "openai"))
			}
		case "openrouter":
			if store.Kind(dst) != "none" || dst.Auth == "none" {
				wallets = append(wallets, dst)
			}
		default:
			wallets = append(wallets, dst)
		}
	}
	return wallets, nil
}

func (u *app) modelPicker() {
	u.modelChoice++
	choiceID := u.modelChoice
	c := u.c
	if u.busy() {
		// Use the local catalog instead of starting another foreground job.
		ids := config.ModelNames(c)
		u.chooseLevel("Model", "Current wallet only. Switch wallets between turns.", choices(ids), slices.Index(ids, c.Model), func(i int, value string) {
			if i >= 0 && i < len(ids) && ids[i] == value {
				// Catalog IDs are opaque, even when they start with a wallet name.
				u.chooseModel(agent.Settings{Switch: true, Model: value}, "", false)
			} else if i >= 0 {
				u.selectModel(value, false)
			}
		})
		u.panel.Filter, u.panel.AllowNew = true, true
		return
	}
	store, err := auth.Read()
	if err != nil {
		u.error(err)
		return
	}
	wallets, err := u.modelWallets(store)
	if err != nil {
		u.error(err)
		return
	}
	if len(wallets) == 0 {
		u.auth()
		return
	}
	// Keep the current wallet first even if the catalog omits its current ID.
	for i, dst := range wallets {
		if walletName(dst) == walletName(c) {
			wallets[0], wallets[i] = wallets[i], wallets[0]
			break
		}
	}
	u.work("Reading models", func(ctx context.Context) completion {
		var values, warnings []string
		for _, dst := range wallets {
			prefix := walletName(dst) + ":"
			var ids []string
			// The current Chat endpoint may expose a public catalog without a key.
			if dst.Provider == config.Chat || store.Kind(dst) != "none" || dst.Auth == "none" {
				rows, err := model.Models(ctx, dst)
				if ctx.Err() != nil {
					return func() queueAction { return restoreDraft }
				}
				if err != nil {
					warnings = append(warnings, prefix+" "+model.DiscoveryError(err))
				}
				for _, r := range rows {
					ids = append(ids, r.ID)
				}
				slices.Sort(ids)
				ids = slices.Compact(ids)
			}
			if len(ids) == 0 {
				ids = config.ModelNames(dst)
			}
			for _, id := range ids {
				values = append(values, prefix+id)
			}
		}
		return func() queueAction {
			if u.panel != nil || choiceID != u.modelChoice {
				return restoreDraft
			}
			for _, warning := range warnings {
				u.say(warning)
			}
			if store.Kind(c) == "chatgpt" {
				u.a.Config.RefreshWindow()
				u.c = u.a.Config
			}
			current := slices.Index(values, walletName(c)+":"+c.Model)
			u.chooseLevel("Model", "Filter or enter wallet:model. Switching shares context with that provider.", choices(values), current, func(i int, s string) {
				if i >= 0 {
					u.setModel(s)
				}
			})
			u.panel.Filter = true
			u.panel.AllowNew = true
			return restoreDraft
		}
	})
}

func (u *app) mcpTools(arg string) {
	list, err := mcp.Load(u.c.Dir, u.c.Project)
	if err != nil {
		u.error(err)
		return
	}
	if len(list) == 0 {
		u.say("No MCP servers yet. Add one with gohand mcp add or mcp.json.")
		return
	}
	if arg == "" {
		rows := choices(list.Names())
		for i := range rows {
			rows[i].Hint = text(list[rows[i].Label].Describe())
		}
		u.choose("MCP servers", "", rows, 0, func(i int, s string) {
			if i >= 0 {
				u.mcpTools(s)
			}
		})
		return
	}
	srv, ok := list[arg]
	if !ok {
		u.say("No MCP server is called '" + arg + "'.")
		return
	}
	u.work("Reading tools from "+arg, func(ctx context.Context) completion {
		r, err := mcp.Run(ctx, arg, srv, 30*time.Second, Item{"op": "tools"})
		return func() queueAction {
			action := u.commandResult(err)
			for _, v := range r.Objects("tools") {
				u.say(v.String("name") + " · " + v.String("description"))
			}
			return action
		}
	})
}

var codeFence = regexp.MustCompile("(?ms)^```[^\\n]*\\n(.*?)^```[ \\t]*$")

func (u *app) copyReply(arg string) {
	n := 1
	if arg != "" && arg != "code" {
		n, _ = strconv.Atoi(arg)
	}
	for _, e := range slices.Backward(u.log) {
		if e["type"] != "assistant" {
			continue
		}
		n--
		if n != 0 {
			continue
		}
		body := e.String("text")
		if arg != "code" {
			u.copyText(body)
			return
		}
		blocks := codeFence.FindAllStringSubmatch(body, -1)
		if len(blocks) == 0 {
			u.show("No code blocks in the last reply.")
			return
		}
		if len(blocks) == 1 {
			u.copyText(blocks[0][1])
			return
		}
		var rows []choice
		for _, block := range blocks {
			line, _, _ := strings.Cut(block[1], "\n")
			rows = append(rows, choice{Label: text(line)})
		}
		u.choose("Copy a code block", "", rows, 0, func(i int, _ string) {
			if i >= 0 {
				u.copyText(blocks[i][1])
			}
		})
		return
	}
	u.show("No matching reply to copy.")
}

func skillText(dir string, project, paths bool) string {
	var lines []string
	for _, s := range config.Skills(dir, project) {
		line := s.Name + "  " + s.Description
		if paths {
			line += "\n    " + s.Path
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "No skills found. Save a SKILL.md under " + config.Path("skills", "<name>") + " or ~/.agents/skills/<name>."
	}
	return strings.Join(lines, "\n")
}
