package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/mcp"
	"gohand/internal/model"
	"gohand/internal/session"
)

var builtins = []choice{
	{Label: "/diff", Hint: "file changes since your last message (/diff all: since the first; /diff PATH: one file)"},
	{Label: "/undo", Hint: "put the files back as they were before your last message"},
	{Label: "/copy", Hint: "copy the model's last reply (/copy 2: the one before it; /copy code: a code block in it)"},
	{Label: "/fork", Hint: "copy this conversation into a new session and go on there (also /branch)"},
	{Label: "/context", Hint: "open the model's editable transcript in $EDITOR"},
	{Label: "/compact", Hint: "summarize older messages now and keep recent context (uses model tokens)"},
	{Label: "/thinking", Hint: "show the model's reasoning summaries (full) or leave them out"},
	{Label: "/export", Hint: "save this session as a web page (or Markdown: /export notes.md)"},
	{Label: "/new", Hint: "start a new session in this directory"},
	{Label: "/resume", Hint: "switch to an earlier session (ctrl+a: every folder's; ctrl+r renames, ctrl+d deletes)"},
	{Label: "/rename", Hint: "give this session a title"},
	{Label: "/status", Hint: "model, credentials, context and cost of this session"},
	{Label: "/quit", Hint: "leave (Ctrl-D also works)"},
	{Label: "/model", Hint: "switch the model"},
	{Label: "/effort", Hint: "reasoning effort, among those the model takes"},
	{Label: "/speed", Hint: "choose a supported OpenAI speed: standard, fast, or ultrafast"},
	{Label: "/window", Hint: "choose a context window: default, extended, or maximum"},
	{Label: "/usage", Hint: "this session's tokens and cost (and your ChatGPT plan's page)"},
	{Label: "/login", Hint: "sign in with ChatGPT, or save an OpenAI or OpenRouter API key"},
	{Label: "/logout", Hint: "remove the ChatGPT sign-in or a saved API key"},
	{Label: "/mcp", Hint: "your MCP servers and their tools"},
	{Label: "/skills", Hint: "the skills a new session here is told about"},
	{Label: "/theme", Hint: "dark or light colours, or auto (the terminal's)"},
	{Label: "/vim", Hint: "vim keys in the input, or back to the usual ones"},
	{Label: "/mouse", Hint: "turn mouse capture off (the terminal selects) or back on (wheel scrolls, drag copies)"},
	{Label: "/help", Hint: "commands and keys"},
}

func (u *app) slash(cmd, arg string) bool {
	switch cmd {
	case "/exit":
		cmd = "/quit"
	case "/clear":
		cmd = "/new"
	case "/branch":
		cmd = "/fork"
	}
	if !slices.ContainsFunc(builtins, func(v choice) bool { return v.Label == cmd }) {
		return false
	}
	if u.busy() && !slices.Contains([]string{"/quit", "/help", "/thinking", "/theme", "/mouse", "/vim", "/copy", "/usage", "/status", "/skills"}, cmd) {
		u.editor.Set(strings.TrimSpace(cmd + " " + arg))
		u.show(cmd + " runs once the model is done; it is back in the input (esc stops the model)")
		return true
	}
	u.push("command", strings.TrimSpace(cmd+" "+arg))
	switch cmd {
	case "/quit":
		u.quit()
	case "/help":
		var b strings.Builder
		for i, v := range u.commands {
			if group := map[int]string{0: "Conversation", 8: "Session", 13: "Model", 18: "Setup", len(builtins): "Your commands"}[i]; group != "" {
				fmt.Fprintf(&b, "\n%s\n", group)
			}
			fmt.Fprintf(&b, "%-13s %s\n", v.Label, v.Hint)
		}
		u.say(strings.TrimSpace(b.String()) + "\n? for shortcuts · pgup to scroll")
	case "/new":
		u.opts.dir = u.c.Dir
		u.open(session.Session{}, false, false)
	case "/fork":
		u.open(u.s, true, false)
	case "/resume":
		if arg != "" {
			s, err := session.Find(arg)
			if err != nil {
				u.error(err)
			} else {
				u.open(s, false, false)
			}
		} else {
			u.pickSession(false)
		}
	case "/rename":
		if arg == "" {
			u.ask("Rename this session", "", u.s.Title, false, u.rename)
		} else {
			u.rename(arg)
		}
	case "/status", "/usage":
		if cmd == "/status" {
			store, _ := auth.Read()
			label := u.c.Model + " · " + u.c.Effort
			if len(u.c.Speeds()) > 0 {
				label += " · speed: " + u.c.Speed()
			}
			u.say(fmt.Sprintf("Session %s · %s\n%s · %s · %s\n%s\n%d skills", u.s.ID, u.c.Dir, u.c.Provider, label, store.Kind(u.c), u.c.Base, len(config.Skills(u.c.Dir, u.c.Project))))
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
		u.say(fmt.Sprintf("%d model calls · %d tool calls · %s in (%s cached) · %s out · %s\nContext %s", m.Calls, m.Tools, count(m.Input), count(m.Cached), count(m.Output), u.s.Cost(), used))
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
		levels := u.c.Efforts()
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
			if v == u.c.Effort {
				rows[i].Hint = "current"
			}
		}
		u.choose("Reasoning effort", "", rows, slices.Index(levels, u.c.Effort), func(i int, _ string) {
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
	case "/diff":
		u.diff(arg)
	case "/undo":
		u.undo()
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
	case "/login":
		u.login()
	case "/logout":
		u.logout()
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

func (u *app) pickSession(initial bool) { u.pickFrom(initial, false) }
func (u *app) pickFrom(initial, all bool) {
	dir := u.opts.dir
	if u.s.Dir != "" {
		dir = u.s.Dir
	}
	if all {
		dir = ""
	}
	list := session.List(dir, true)
	if len(list) == 0 {
		if initial {
			u.open(session.Session{}, false, true)
		} else {
			u.say("No earlier sessions in this directory.")
		}
		return
	}
	rows := make([]choice, len(list))
	for i, s := range list {
		rows[i] = choice{Label: text(s.Title), Hint: s.Asked.Format("Jan 02 15:04") + " · " + s.ID + " · " + text(s.Dir)}
	}
	u.choose("Resume a session", "ctrl+a: all folders · ctrl+r: rename · ctrl+d: delete", rows, 0, func(i int, _ string) {
		if i < 0 {
			if initial {
				u.quit()
			}
			return
		}
		u.open(list[i], initial && u.opts.fork, initial)
	})
	u.panel.Filter = true
	u.panel.Extra = func(k string, i int) bool {
		if k == "\x01" {
			u.pickFrom(initial, !all)
			return true
		}
		if i < 0 {
			return false
		}
		s := list[i]
		switch k {
		case "\x12":
			u.ask("Rename session", s.ID, s.Title, false, func(v string) { u.error(s.Rename(v)); u.pickFrom(initial, all) })
		case "\x04":
			if s.ID == u.s.ID {
				u.show("This session is open")
				return true
			}
			u.choose("Move this session to the trash?", s.Title, choices([]string{"Cancel", "Delete session"}), 0, func(i int, _ string) {
				if i == 1 {
					u.error(s.Remove(true))
				}
				u.pickFrom(initial, all)
			})
		default:
			return false
		}
		return true
	}
}

func (u *app) setModel(value string) {
	c := u.c
	parts := strings.Fields(value)
	if len(parts) == 0 {
		return
	}
	if err := c.SetModel(parts[0]); err != nil {
		u.error(err)
		return
	}
	if len(parts) > 1 {
		if err := c.SetEffort(parts[1]); err != nil {
			u.error(err)
			return
		}
	}
	if err := u.a.Update(c); err != nil {
		u.error(err)
		return
	}
	u.c = c
	u.save("model", c.Model)
	u.save("reasoning_effort", c.Effort)
	if speed := u.opts.flags.String("speed"); speed != "" && speed != c.Speed() {
		delete(u.opts.flags, "speed")
	}
	u.opts.flags["model"] = c.Model
	u.opts.flags["reasoning_effort"] = c.Effort
	u.show("Model: " + c.Model + " · " + c.Effort)
}

func (u *app) modelPicker() {
	c := u.c
	show := func(values []string) {
		u.choose("Model", "Type to filter, or enter a model id", choices(values), slices.Index(values, c.Model), func(i int, s string) {
			if i >= 0 {
				u.setModel(s)
			}
		})
		u.panel.Filter = true
		u.panel.AllowNew = true
	}
	store, err := auth.Read()
	if err != nil {
		u.error(err)
		return
	}
	if store.Kind(c) == "none" && c.Auth != "none" && c.Provider == config.Responses {
		show(config.ModelNames(c))
		return
	}
	u.work("Reading models", func(ctx context.Context) completion {
		rows, err := model.Models(ctx, c)
		stopped := ctx.Err() != nil
		return func() queueAction {
			if stopped {
				return restoreDraft
			}
			if err != nil {
				u.say(model.DiscoveryError(err))
			}
			if len(rows) == 0 {
				show(config.ModelNames(c))
				return restoreDraft
			}
			if store.Kind(c) == "chatgpt" {
				u.a.Config.RefreshWindow()
				u.c = u.a.Config
			}
			var values []string
			for _, r := range rows {
				values = append(values, r.ID)
			}
			slices.Sort(values)
			show(slices.Compact(values))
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
