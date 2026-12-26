package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/shell"
	"gohand/internal/termui"
)

// A recovered draft's Enter action depends on the selected completion as
// well as the text. History can restore identical text with a different menu.
type draftView struct {
	text, completion string
	id               uint64 // two drafts can have identical markers but different attachments
	reviewing        bool
	remaining        int
}

func (u *app) draftView() draftView {
	d := draftView{id: u.editor.Revision, text: u.editor.Text, reviewing: u.reviewingDraft, remaining: len(u.recovered)}
	if len(u.menu) != 0 {
		d.completion = u.menu[u.menuAt].Label
	}
	return d
}

// The parent prompt and its settings must be visible together before
// Enter can confirm a recovered draft or a rolled-back selection.
func (u *app) draftVisible() bool {
	return u.panel == nil && u.view == nil && !u.searching && !u.shortcuts
}

// Inspect only the resulting editor state, once per terminal read. A paste
// followed by Enter in the same batch goes straight to the normal request.
func (u *app) handleKeys(keys []string) {
	before := u.draftView()
	// The screen is painted between reads, never between keys in a read.
	// A second Enter must not confirm a newly revealed panel or draft.
	panel, view := u.panel, u.view
	visible := u.draftVisible()
	for _, k := range keys {
		if u.quitting {
			return
		}
		if k == termui.Enter && (u.panel != panel || u.view != view || !visible && u.draftVisible()) {
			continue
		}
		// History recall can replace a recovered prompt without advancing it.
		if u.reviewingDraft && u.draftVisible() && (!visible || u.draftView() != before) {
			if k == termui.Enter || !u.busy() && (k == termui.Esc || k == "\x03") {
				continue
			}
		}
		u.key(k)
	}
	// Never touch the client while a foreground worker owns it.
	if u.busy() || u.quitting || u.a == nil || u.opts.settings["preconnect"] == false {
		return
	}
	if before.text == u.editor.Text {
		return
	}
	text := strings.TrimSpace(u.editor.Text)
	if text == "" || text[0] == '/' || text[0] == '!' || u.panel != nil || u.searching {
		u.a.Client.CancelPreconnect()
		return
	}
	u.a.Preconnect(u.ctx)
}

func (u *app) key(k string) {
	if k == termui.FocusIn || k == termui.FocusOut {
		u.blurred = k == termui.FocusOut
		u.hover = nil
		return
	}
	defer u.pruneDrafts()
	u.finishLevelSave()
	// This key may itself have rolled back the displayed speed or effort.
	if k == termui.Enter && u.levelRollback && u.draftVisible() {
		return
	}
	if strings.HasPrefix(k, "\x1b]") {
		u.background(k)
		return
	}
	if k == "\x0c" {
		u.screen.Reset()
		return
	}
	if u.view != nil {
		u.workerKey(k)
		return
	}
	if strings.HasPrefix(k, "\x1b[<") {
		u.mouse(k)
		return
	}
	u.hover = nil
	u.selection.clear()
	if u.panel != nil {
		u.panel.Key(k)
		return
	}
	if u.a == nil {
		return
	}
	if k == termui.End && u.scroll > 0 {
		u.scroll = 0
		return
	}
	if u.shortcuts {
		switch k {
		case termui.Down, termui.PgDn:
			u.page++
			return
		case termui.Up, termui.PgUp:
			u.page--
			return
		case termui.Enter, termui.Esc, "?", "\x03":
			u.shortcuts = false
			return
		default:
			u.shortcuts = false
		}
	}
	if u.searching {
		switch {
		case k == termui.Esc || k == "\x03":
			u.searching = false
		case k == termui.Enter || k == termui.Up || k == "\x06" || k == "\x10" || u.moving && k == "n":
			u.jump(-1)
		case k == "\n" || k == termui.Down || k == "\x0e" || u.moving && k == "N":
			u.jump(1)
		default:
			if data, ok := strings.CutPrefix(k, termui.Paste); ok {
				u.find.Insert(strings.ReplaceAll(text(data), "\n", " "))
			} else {
				u.find.Key(k)
			}
			u.jump(0)
		}
		return
	}
	var ed = &u.editor
	if k != termui.Esc {
		u.lastEsc = time.Time{}
	}
	if len(u.menu) > 0 {
		switch k {
		case termui.Up, "\x10":
			u.menuAt = (u.menuAt + len(u.menu) - 1) % len(u.menu)
			return
		case termui.Down, "\x0e":
			u.menuAt = (u.menuAt + 1) % len(u.menu)
			return
		case termui.Esc:
			u.menu = nil
			return
		case "\t", termui.Enter:
			current := u.menu[u.menuAt].Label
			slash := strings.HasPrefix(current, "/")
			suffix := " "
			if strings.HasSuffix(current, "/") {
				suffix = ""
			}
			if slash && k == termui.Enter {
				if slices.ContainsFunc(u.menu, func(row choice) bool { return row.Label == ed.Text }) && u.menuAt == 0 {
					current = ed.Text
				}
				ed.Set(current)
				u.menu = nil
				break
			}
			ed.Replace(u.replace, current+suffix)
			u.refreshMenu()
			return
		}
	}
	switch k {
	case termui.PgUp:
		u.scroll += max(1, u.viewport-2)
		return
	case termui.PgDn:
		u.scroll -= max(1, u.viewport-2)
		return
	case "\x05":
		if ed.Text != "" {
			ed.Key(k)
		} else {
			u.scroll = 0
		}
		return
	case "\x1b[1;3A", "\x1b[1;3B":
		u.messageJump(k == "\x1b[1;3B")
		return
	case "\x06":
		u.searching = true
		u.match, u.matches, u.moving = 0, 0, false
		u.find.Set("")
		return
	case "\x0f":
		u.expanded = !u.expanded
		u.scroll = 0
		if u.expanded {
			u.show("Showing every command and its output · ctrl+o to fold")
		} else {
			u.show("Commands folded · ctrl+o to show them")
		}
		return
	case termui.Smaller, termui.Larger:
		if k == termui.Smaller {
			u.window(-1)
		} else {
			u.window(1)
		}
		return
	case termui.Slower, termui.Faster:
		step := 1
		if k == termui.Slower {
			step = -1
		}
		u.speed(step)
		return
	case termui.Lower, termui.Raise:
		step := 1
		if k == termui.Lower {
			step = -1
		}
		u.effort(step)
		return
	case "\x1bp":
		u.modelPicker()
		return
	case "\x07":
		u.editDraft(u.edit)
		return
	case "\x12":
		var values []choice
		for i := len(u.history) - 1; i >= 0; i-- {
			values = append(values, choice{Label: strings.ReplaceAll(expandPastes(u.history[i], u.historyBindings[i].pastes), "\n", " ")})
		}
		draft := u.draftView()
		u.choose("Message history", "", values, 0, func(i int, _ string) {
			if i >= 0 && u.reviewingDraft && u.draftView() != draft {
				u.show("Draft restored · reopen history to replace it")
				return
			}
			if i >= 0 {
				u.recall(len(u.history) - 1 - i)
				u.refreshMenu()
			}
		})
		u.panel.Filter = true
		return
	case "\x16":
		u.pasteImage()
		return
	case "?":
		if ed.Text == "" {
			u.shortcuts = true
			u.page = 0
			return
		}
	case termui.Esc, "\x03":
		if u.busy() {
			if u.closing && k == "\x03" {
				u.quit()
				return
			}
			u.interrupt()
			return
		}
		if k == "\x03" {
			if ed.Text == "" {
				u.quit()
			} else {
				ed.Set("")
				u.menu = nil
				u.nextRecovered()
			}
			return
		}
		if ed.Key(k) {
			return
		}
		if time.Since(u.lastEsc) < time.Second {
			if ed.Text != "" {
				ed.Set("")
				u.nextRecovered()
			} else {
				u.rewind()
			}
			u.lastEsc = time.Time{}
			return
		}
		u.lastEsc = time.Now()
		u.show("Esc again to clear or rewind")
		return
	case "\x04":
		if ed.Text == "" {
			if !u.busy() {
				u.quit()
			} else {
				u.show("esc to stop")
			}
			return
		}
	case termui.Enter:
		if strings.HasSuffix(ed.Before(), "\\") {
			ed.Replace(1, "\n")
			u.refreshMenu()
			return
		}
		draft := ed.Text
		ed.Set("")
		u.savedDraft = editorDraft{}
		u.menu = nil
		u.historyAt = len(u.history)
		u.scroll = 0
		u.submit(draft)
		u.nextRecovered()
		return
	case termui.Up:
		if ed.Text == "" && u.busy() && len(u.queued) > 0 {
			n := len(u.queued) - 1
			if m, ok := u.a.Unqueue(u.queued[n].ID); ok {
				u.setDraft(u.queuedDraft(u.queued[n]))
				u.reviewingDraft = m.Restore || u.queued[n].Recovered
				u.queued = u.queued[:n]
			} else {
				u.show("That message is already on its way.")
			}
			return
		}
	}
	if data, pasted := strings.CutPrefix(k, termui.Paste); pasted {
		u.paste(data)
	} else if !ed.KeyWithClipboard(k, u) {
		switch k {
		case termui.Up, "\x10":
			if u.historyAt > 0 {
				u.recall(u.historyAt - 1)
			}
		case termui.Down, "\x0e":
			if u.historyAt < len(u.history) {
				if u.historyAt+1 == len(u.history) {
					u.historyAt++
					u.setDraft(u.savedDraft)
					u.savedDraft = editorDraft{}
				} else {
					u.recall(u.historyAt + 1)
				}
			}
		}
	}
	u.refreshMenu()
}

// Advance only after a deliberate submit or discard, never on a worker event.
func (u *app) nextRecovered() {
	if u.editor.Text != "" {
		return
	}
	// Enter or discard ends this draft even if the editor retains a cut buffer.
	u.editor.Images, u.editor.Pastes = nil, nil
	u.reviewingDraft = len(u.recovered) != 0
	if u.reviewingDraft {
		u.historyAt, u.savedDraft = len(u.history), editorDraft{}
		u.setDraft(u.recovered[0])
		u.recovered = u.recovered[1:]
		u.menu = nil
	}
}

func (u *app) resetMenu() {
	u.commands = slices.Clone(builtins)
	mine := config.Commands(u.c)
	var names []string
	for name := range mine {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		u.commands = append(u.commands, choice{Label: "/" + name, Hint: mine[name].Description})
	}
	u.menu = nil
}

func isSubsequence(query, name string) bool {
	for _, r := range query {
		var found bool
		_, name, found = strings.Cut(name, string(r))
		if !found {
			return false
		}
	}
	return true
}

func (u *app) refreshMenu() {
	u.menu = nil
	u.menuAt = 0
	before := u.editor.Before()
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \n\t") {
		u.replace = len(before)
		label := strings.ToLower(before)
		query := label[1:]
		var substrings, subsequences []choice
		for _, row := range u.commands {
			name := strings.ToLower(strings.TrimPrefix(row.Label, "/"))
			switch strings.Index(name, query) {
			case 0:
				u.menu = append(u.menu, row)
			case -1:
				if isSubsequence(query, name) {
					subsequences = append(subsequences, row)
				}
			default:
				substrings = append(substrings, row)
			}
		}
		u.menu = append(u.menu, substrings...)
		u.menu = append(u.menu, subsequences...)
		// Hidden aliases must still win on Enter when a suggestion matches.
		if target, ok := slashAliases[label]; ok && len(u.menu) > 0 {
			hint := "alias for " + target
			if target == "" {
				hint = "use /auth instead"
			}
			u.menu = slices.DeleteFunc(u.menu, func(row choice) bool { return row.Label == label })
			u.menu = slices.Insert(u.menu, 0, choice{Label: label, Hint: hint})
		}
		return
	}
	word := before[strings.LastIndexAny(before, " \t\n")+1:]
	if !strings.HasPrefix(word, "@") {
		return
	}
	u.replace = len(word)
	if u.files == nil {
		u.files = indexFiles(u.c.Dir)
	}
	query := strings.ToLower(word[1:])
	for _, f := range u.files {
		if strings.Contains(strings.ToLower(f), query) {
			u.menu = append(u.menu, choice{Label: "@" + f})
			if len(u.menu) == 100 {
				break
			}
		}
	}
}

func indexFiles(dir string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "ls-files", "-z", "-co", "--exclude-standard")
	cmd.Dir = dir
	out, err := cmd.Output()
	var names []string
	if err == nil {
		names = strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	} else {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == dir {
				return nil
			}
			if len(names) >= 20000 {
				return fs.SkipAll
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") || slices.Contains([]string{"node_modules", "__pycache__", "venv", "dist", "target", "build"}, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			name, _ := filepath.Rel(dir, path)
			names = append(names, name)
			return nil
		})
	}
	seen := map[string]bool{}
	var list []string
	for _, name := range names[:min(len(names), 20000)] {
		if name == "" || strings.ContainsAny(name, "\n\r\x1b") || strings.Contains(name, "node_modules/") || strings.Contains(name, "__pycache__/") {
			continue
		}
		list = append(list, name)
		for i := range name {
			if name[i] == '/' && !seen[name[:i+1]] {
				list = append(list, name[:i+1])
				seen[name[:i+1]] = true
			}
		}
	}
	slices.Sort(list)
	return list
}

func (u *app) submit(raw string) {
	u.finishLevelSave()
	v := strings.TrimSpace(raw)
	if v == "" {
		return
	}
	literal := !strings.HasPrefix(raw, v)
	cmd, rest, _ := strings.Cut(v, " ")
	cmd = strings.ToLower(cmd)
	rest = strings.TrimSpace(rest)
	if !literal && strings.HasPrefix(v, "!") {
		u.userShell(v)
		return
	}
	args, prompt, offsets := raw, raw, []int{0}
	if !literal && strings.HasPrefix(v, "/") {
		if u.slash(cmd, rest) {
			return
		}
		if template, ok := config.Commands(u.c)[cmd[1:]]; ok {
			args = rest
			prompt, offsets = template.Expand(args)
		} else if !strings.Contains(cmd[1:], "/") && !files.Exists(cmd) {
			u.say("No command " + cmd + ". /help lists them; a space first sends it to the model.")
			u.editor.Set(raw)
			return
		}
	}
	if !u.busy() && auth.Problem(u.c) != nil {
		u.editor.Set(raw)
		u.auth()
		return
	}
	msg, omitted := u.composePrompt(args, prompt, offsets)
	// A recalled or recovered draft may predate the current model. Check
	// before taking it out of the editor or forwarding a live steer.
	if err := msg.FitImages(u.c.ImageLimit); err != nil {
		u.error(err)
		u.editor.Set(raw)
		return
	}
	draft := u.rememberDraft(raw, omitted)
	if u.busy() {
		u.queue(draft, msg)
		return
	}
	u.addUser(Item{"text": strings.TrimSpace(expandPastes(raw, u.editor.Pastes)), "attachments": msg.Images})
	u.startTurn(msg)
}

func (u *app) rememberDraft(raw string, omitted []string) string {
	// Keep the typed form and its bindings. Only the expanded command
	// determines which markers are quoted, and the user may edit the draft
	// before resending. Drop only screenshots actually refused by the limit.
	draft := raw
	for _, key := range omitted {
		draft = strings.ReplaceAll(draft, key, "[reattach image]")
	}
	bindings := u.bindingsFor(draft)
	if bindings.images != nil || bindings.pastes != nil {
		if u.historyBindings == nil {
			u.historyBindings = make(map[int]promptBindings)
		}
		u.historyBindings[len(u.history)] = bindings
	}
	// Keep the typed form for recall. Expanding a pasted ! or / here would
	// turn literal model input into an executable command on the next Enter.
	u.history = append(u.history, draft)
	u.historyAt = len(u.history)
	return draft
}

func (u *app) queue(draft string, msg agent.Message) {
	u.queued = append(u.queued, queuedMessage{Draft: draft, History: len(u.history), Recovered: u.reviewingDraft, QueuedInput: u.a.QueueTurn(cliTurn(u.c, msg))})
}

const shellShared = "The model will see this output with your next message (!! runs without sharing)."

func (u *app) userShell(s string) {
	share := !strings.HasPrefix(s, "!!")
	command := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "!"), "!"))
	if command == "" {
		return
	}
	c := u.c
	c.Shell = nil
	origin, a, background := u.s, u.a, u.busy()
	file := origin.File(".shell-" + files.ID(4))
	run := func(ctx context.Context) completion {
		r, err := shell.Run(ctx, c, "", command, file, 86400)
		os.Remove(file)
		out := obj.Truncate(r.Output, c.OutputLimit, "\n…[output truncated]…\n")
		result := agent.ShellOutput{Command: command, Output: out, Exit: r.Code}
		// A foreground command finishes before the terminal settles settings.
		// Include its output in the same budget check as typed follow-ups.
		if !background && share && err == nil {
			a.QueueShell(result)
		}
		return func() queueAction {
			// A background command may outlive its turn and the selected session.
			active := u.s.ID == origin.ID
			if err != nil {
				if active {
					u.show("stopped: " + command)
				}
				return restoreDraft
			}
			if active {
				u.log = append(u.log, result.Event().With(Item{"type": "shell"}))
			}
			if !share {
				return sendQueued
			}
			if !active {
				// Reopen without UI callbacks: even a context-edit notice from
				// the original session must not appear in the new conversation.
				cfg, err := origin.Config()
				if err != nil || cfg.Provider != c.Provider || cfg.Base != c.Base {
					return restoreDraft
				}
				if a, err := agent.New(origin, cfg); err == nil {
					_ = a.ShareShell(result)
				}
				return restoreDraft
			}
			if c.Provider != u.c.Provider || c.Base != u.c.Base {
				u.say("Provider changed. This shell output was not shared.")
				return restoreDraft
			}
			if !background {
				return sendQueued // settlement reports whether the save succeeded
			}
			if u.busy() {
				u.a.QueueShell(result)
				u.say("Shell output queued for the model (!! runs without sharing).")
			} else {
				// A delayed shell event may arrive before the idle save's next paint.
				u.finishLevelSave()
				if err := u.a.ShareShell(result); err != nil {
					u.error(err)
					return restoreDraft
				}
				u.s = u.a.Session
				u.say(shellShared)
			}
			return sendQueued
		}
	}
	if background {
		// A background result may update its session, never settle the
		// foreground worker's queued input.
		go func() {
			done := run(u.ctx)
			u.events <- event{done: func() { done() }}
		}()
	} else {
		u.work("Running "+command, run)
		u.output = file
	}
}

// Markdown quote lines are literal, even if they mention a live draft
// marker or a local image path. Keep the original text for the model.
var quoteLine = regexp.MustCompile(`(?m)^> [^\n]*`)

func unquoted(text string) string {
	if !strings.Contains(text, "> ") {
		return text
	}
	return quoteLine.ReplaceAllString(text, "")
}

func replaceUnquoted(text string, pattern *regexp.Regexp, replace func(string) string) string {
	if !strings.Contains(text, "> ") {
		return pattern.ReplaceAllStringFunc(text, replace)
	}
	var out strings.Builder
	for line := range strings.SplitAfterSeq(text, "\n") {
		if !strings.HasPrefix(line, "> ") {
			line = pattern.ReplaceAllStringFunc(line, replace)
		}
		out.WriteString(line)
	}
	return out.String()
}

var draftMarker = regexp.MustCompile(`\[(?:Image #\d+|Pasted text #\d+ \+\d+ lines)\]`)

func expandPastes(draft string, pastes map[string]string) string {
	if len(pastes) == 0 {
		return draft
	}
	return expandMarkers(draft, draft, []int{0}, pastes, nil)
}

// Expand pastes in one pass for the terminal, external editor and model.
// Only visit markers from the draft, never literal text introduced by
// expanding a paste or a command template.
func expandMarkers(args, prompt string, offsets []int, pastes map[string]string, visit func(key string, at int, quoted bool)) string {
	markers := draftMarker.FindAllStringIndex(args, -1)
	var text strings.Builder
	last := 0
	for _, at := range offsets {
		for _, span := range markers {
			start, end := at+span[0], at+span[1]
			text.WriteString(prompt[last:start])
			last = end
			key := prompt[start:end]
			// Check the line as it will be sent. A preceding paste can
			// introduce a new quote even if the draft had none.
			prefix := text.String()
			quoted := strings.HasPrefix(prefix[strings.LastIndexByte(prefix, '\n')+1:], "> ")
			if body, ok := pastes[key]; ok && !quoted {
				text.WriteString(body)
				continue
			}
			if visit != nil {
				visit(key, text.Len(), quoted)
			}
			text.WriteString(key)
		}
	}
	if last == 0 {
		return prompt
	}
	text.WriteString(prompt[last:])
	return text.String()
}

// Collect only at editor eviction boundaries, not on every keystroke.
// Parked drafts and history keep their own bindings, outside the editor.
func (u *app) pruneDrafts() {
	if len(u.thumbnails) == 0 {
		return
	}
	var keep map[string]bool
	mark := func(text string) {
		for _, key := range draftMarker.FindAllString(text, -1) {
			if keep == nil {
				keep = map[string]bool{}
			}
			keep[key] = true
		}
	}
	if !u.editor.VisitRetained(mark) {
		return
	}
	// Prepared thumbnails can move to a delivered prompt without making
	// the queued images available to the active editor.
	for k := range u.thumbnails {
		if !keep[k] && !slices.ContainsFunc(u.queued, func(q queuedMessage) bool { return strings.Contains(q.Draft, k) }) {
			delete(u.thumbnails, k)
		}
	}
}

func (u *app) inQuote() bool {
	before := u.editor.Before()
	return strings.HasPrefix(before[strings.LastIndexByte(before, '\n')+1:], "> ")
}

func (u *app) paste(data string) {
	data = strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\r", "\n")
	if u.inQuote() {
		u.editor.Insert(strings.ReplaceAll(text(data), "\n", "\n> "))
		return
	}
	if !strings.Contains(data, "\n") && imageName.MatchString(strings.TrimSpace(data)) {
		if path := u.imagePath(data); path != "" {
			if b, err := model.ReadImage(path, model.ImageMax); err == nil {
				u.addImage(b)
				return
			}
		}
	}
	lines := strings.Count(data, "\n") + 1
	if len(data) > 1500 && utf8.RuneCountInString(data) > 1500 || lines > 20 {
		data = u.editor.BindPaste(data, "") + " "
	}
	u.editor.Insert(text(data))
}

// A cut buffer outlives Enter and history navigation, but its markers are
// not active in a new draft until the user deliberately yanks the text.
func (u *app) Cut(s string) {
	u.cutDraft = editorDraft{text: s, bindings: u.bindingsFor(s)}
}

func (u *app) Yank() string {
	bindings := u.cutDraft.bindings
	rebound := make(map[string]string)
	return draftMarker.ReplaceAllStringFunc(u.cutDraft.text, func(key string) string {
		if k, ok := rebound[key]; ok {
			return k
		}
		k := key
		if url, ok := bindings.images[key]; ok {
			k = u.editor.BindImage(url, u.cutDraft.text)
		} else if body, ok := bindings.pastes[key]; ok {
			k = u.editor.BindPaste(body, u.cutDraft.text)
		}
		rebound[key] = k
		return k
	})
}

func (u *app) addImage(data []byte) {
	if u.inQuote() {
		u.show("Move outside the quote to attach an image")
		return
	}
	b, err := model.Prepare(data, u.c.ImageLimit)
	if err != nil {
		u.show(err.Error())
		return
	}
	u.editor.Insert(u.editor.BindImage(model.DataURL(b), "") + " ")
}

func (u *app) currentDraft() editorDraft {
	return editorDraft{text: u.editor.Text, bindings: u.bindingsFor(u.editor.Text)}
}

// Keep even temporarily quoted markers. Quotes suppress expansion, not
// the draft's ownership of the attachment.
func (u *app) bindingsFor(text string) promptBindings {
	var bindings promptBindings
	for _, key := range draftMarker.FindAllString(text, -1) {
		if url, ok := u.editor.Images[key]; ok {
			if bindings.images == nil {
				bindings.images = make(map[string]string)
			}
			bindings.images[key] = url
		}
		if body, ok := u.editor.Pastes[key]; ok {
			if bindings.pastes == nil {
				bindings.pastes = make(map[string]string)
			}
			bindings.pastes[key] = body
		}
	}
	return bindings
}

func (u *app) queuedDraft(q queuedMessage) editorDraft {
	return editorDraft{text: q.Draft, bindings: u.historyBindings[q.History-1]}
}

func (u *app) setDraft(d editorDraft) {
	u.editor.Set(d.text)
	u.editor.Images, u.editor.Pastes = map[string]string{}, map[string]string{}
	maps.Copy(u.editor.Images, d.bindings.images)
	maps.Copy(u.editor.Pastes, d.bindings.pastes)
}

func (u *app) recall(index int) {
	if u.historyAt == len(u.history) {
		u.savedDraft = u.currentDraft()
	}
	u.historyAt = index
	bindings, ok := u.historyBindings[index]
	u.setDraft(editorDraft{text: u.history[index], bindings: bindings})
	if ok && bindings.images == nil && bindings.pastes == nil {
		// Restore persisted prompts only on first recall. Keep their
		// bindings in history, not in the parked or next draft.
		u.history[index] = u.restorePrompt(u.history[index], bindings.saved, bindings.markers)
		u.editor.Set(u.history[index])
		if restored := u.currentDraft().bindings; restored.images != nil {
			u.historyBindings[index] = restored
		} else {
			delete(u.historyBindings, index) // resolved literal, not a legacy entry on the next recall
		}
	}
}

func hasCommandPrefix(text string) bool {
	return strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/")
}

// Disk history contains expanded model input, not typed commands. Escape
// it only after resolving image markers at their original byte offsets.
func (u *app) restorePrompt(text string, attachments, markers []Item) string {
	text = u.restoreImages(text, attachments, markers)
	if hasCommandPrefix(text) {
		return " " + text
	}
	return text
}

// Pasted examples and templates may spell a real marker verbatim. Restore
// only its recorded occurrences; never bind the example to the screenshot.
func (u *app) restoreImages(text string, attachments, markers []Item) string {
	if markers != nil {
		var out strings.Builder
		bound := map[int]string{0: "[reattach image]"}
		last := 0
		for _, m := range markers {
			at, key, n := m.Int("at"), m.String("marker"), m.Int("image")
			if at < last || at > len(text) || !strings.HasPrefix(text[at:], key) || imageMarker.FindString(key) != key || key == "" {
				continue
			}
			if _, ok := bound[n]; !ok {
				bound[n] = "[reattach image]"
				if n > 0 && n <= min(len(attachments), maxAttachments) {
					ref := attachments[n-1].String("image_url")
					if data, _, err := model.Attachment(u.s.Path, ref); err == nil {
						bound[n] = u.editor.BindImage(model.DataURL(data), text)
					}
				}
			}
			out.WriteString(text[last:at])
			out.WriteString(bound[n])
			last = at + len(key)
		}
		out.WriteString(text[last:])
		return out.String()
	}
	// Legacy sessions saved unique markers in first-use order, then paths.
	bindings := map[string]string{}
	var keys []string
	body := unquoted(text)
	for _, key := range imageMarker.FindAllString(body, -1) {
		if _, ok := bindings[key]; !ok {
			keys = append(keys, key)
			bindings[key] = "[reattach image]"
		}
	}
	if len(keys) == 0 {
		return text
	}
	// Never guess when a marker was literal or the saved list also
	// includes images from paths. Never open an arbitrary URL or path.
	if len(keys) == len(attachments) && len(keys) <= maxAttachments && !imageName.MatchString(body) {
		for i, key := range keys {
			ref := attachments[i].String("image_url")
			if ref != "" && u.editor.Images[key] == ref {
				bindings[key] = key
			} else if data, _, err := model.Attachment(u.s.Path, ref); err == nil {
				bindings[key] = u.editor.BindImage(model.DataURL(data), text)
			}
		}
	}
	return replaceUnquoted(text, imageMarker, func(key string) string { return bindings[key] })
}

const maxAttachments = 8

var imageName = regexp.MustCompile(`(?i)'[^'\n]+?\.(?:png|jpe?g|gif|webp)'|"[^"\n]+?\.(?:png|jpe?g|gif|webp)"|(?:[^\s'"\\]|\\.)+?\.(?:png|jpe?g|gif|webp)\b`)
var imageMarker = regexp.MustCompile(`\[Image #\d+\]`)

func (u *app) imagePath(raw string) string {
	p := strings.Trim(strings.TrimSpace(raw), "\"'")
	if strings.HasPrefix(p, "~/") {
		p = filepath.Join(os.Getenv("HOME"), p[2:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(u.c.Dir, p)
	}
	if files.Exists(p) {
		return p
	}
	p = strings.ReplaceAll(p, `\ `, " ")
	if files.Exists(p) {
		return p
	}
	p = strings.NewReplacer(" AM.", "\u202fAM.", " PM.", "\u202fPM.").Replace(p)
	if files.Exists(p) {
		return p
	}
	return ""
}

func (u *app) compose(v string) agent.Message {
	msg, _ := u.composePrompt(v, v, []int{0})
	return msg
}

// Use the final line layout for quotes, but only bind markers that came
// from the draft. Neither template examples nor paste contents can attach
// a screenshot. File paths can still come from the full expanded prompt.
func (u *app) composePrompt(args, prompt string, offsets []int) (m agent.Message, omitted []string) {
	seen := map[string]bool{}
	add := func(url string) bool {
		if len(m.Images) == maxAttachments {
			u.show(fmt.Sprintf("Only %d images can be attached per message.", maxAttachments))
			return false
		}
		m.Images = append(m.Images, Item{"type": "input_image", "detail": "auto", "image_url": url})
		return true
	}
	indices := map[string]int{} // one-based; zero means refused by the limit
	m.Text = expandMarkers(args, prompt, offsets, u.editor.Pastes, func(key string, at int, quoted bool) {
		url := u.editor.Images[key]
		if quoted || url == "" {
			return
		}
		n, ok := indices[key]
		if !ok {
			if add(url) {
				n = len(m.Images)
			} else {
				omitted = append(omitted, key)
			}
			indices[key] = n
		}
		m.ImageMarkers = append(m.ImageMarkers, Item{"at": at, "marker": key, "image": n})
	})
	if m.ImageMarkers == nil && imageMarker.MatchString(m.Text) {
		m.ImageMarkers = []Item{} // all literal, unlike a legacy prompt with unknown bindings
	}
	for _, raw := range imageName.FindAllString(unquoted(m.Text), -1) {
		path := u.imagePath(raw)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		b, err := model.ReadImage(path, model.ImageMax)
		if err == nil {
			b, err = model.Prepare(b, u.c.ImageLimit)
		}
		if err != nil {
			u.say(raw + " was not attached (" + err.Error() + ")")
			continue
		}
		add(model.DataURL(b))
		if len(m.Images) == maxAttachments {
			break
		}
	}
	return m, omitted
}

func (u *app) pasteImage() {
	ctx, cancel := context.WithTimeout(u.ctx, 6*time.Second)
	defer cancel()
	var b []byte
	if runtime.GOOS == "darwin" {
		f, err := os.CreateTemp("", "clipboard-*.png")
		if err != nil {
			u.error(err)
			return
		}
		f.Close()
		defer os.Remove(f.Name())
		exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf("set f to open for access POSIX file %q with write permission\ntry\nwrite (the clipboard as «class PNGf») to f\nend try\nclose access f", f.Name())).Run()
		b, _ = os.ReadFile(f.Name())
	} else if os.Getenv("WAYLAND_DISPLAY") != "" {
		b, _ = exec.CommandContext(ctx, "wl-paste", "--type", "image/png").Output()
	} else {
		b, _ = exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output()
	}
	if len(b) > 0 {
		u.addImage(b)
	} else {
		u.show("No image on the clipboard (Cmd+V pastes text)")
	}
}

func (u *app) copyText(data string) {
	cmd := exec.Command("pbcopy")
	if runtime.GOOS != "darwin" {
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			cmd = exec.Command("wl-copy")
		} else {
			cmd = exec.Command("xclip", "-selection", "clipboard")
		}
	}
	cmd.Stdin = strings.NewReader(data)
	if err := cmd.Run(); err != nil {
		fmt.Print("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(data)) + "\a")
	}
	u.show("Copied")
}

func (u *app) edit(path string) error {
	ed := os.Getenv("VISUAL")
	if ed == "" {
		ed = os.Getenv("EDITOR")
	}
	if ed == "" {
		ed = "vi"
	}
	cmd := exec.Command("sh", "-c", ed+` "$1"`, "editor", path)
	cmd.Dir = u.c.Dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	u.screen.Close()
	err := cmd.Run()
	if restart := u.screen.Start(); restart != nil {
		u.quit()
		return restart
	}
	return err
}

// Only unexpanded (quoted) paste markers should keep their bindings.
// A paste can itself contain a literal marker, so resolve collisions while
// we can still tell the real marker in the draft from the pasted example.
func externalDraft(ed *termui.Editor) string {
	draft, pastes := ed.Text, ed.Pastes
	ed.Pastes = make(map[string]string)
	expanded := expandMarkers(draft, draft, []int{0}, pastes, func(key string, _ int, _ bool) {
		if body, ok := pastes[key]; ok {
			ed.Pastes[key] = body
		}
	})
	rename := func(bindings *map[string]string, bind func(string, string) string) {
		for key, value := range *bindings {
			if strings.Count(expanded, key) > 1 {
				ed.Text = strings.ReplaceAll(ed.Text, key, bind(value, expanded))
				delete(*bindings, key) // bind copied the map
			}
		}
	}
	rename(&ed.Images, ed.BindImage)
	rename(&ed.Pastes, ed.BindPaste)
	if ed.Text != draft {
		return expandPastes(ed.Text, pastes)
	}
	return expanded
}

func (u *app) editDraft(edit func(string) error) {
	f, err := os.CreateTemp("", "gohand-*.md")
	if err != nil {
		u.error(err)
		return
	}
	defer os.Remove(f.Name())
	// Work on a copy: an unchanged or cancelled edit preserves undo history.
	ed := u.editor
	expanded := externalDraft(&ed)
	_, err = f.WriteString(expanded)
	if err := errors.Join(err, f.Close()); err != nil {
		u.error(err)
		return
	}
	if err := edit(f.Name()); err != nil {
		u.error(err)
		return
	}
	edited, err := os.ReadFile(f.Name())
	if err != nil {
		u.error(err)
		return
	}
	draft := strings.TrimRight(string(edited), "\r\n")
	if draft == strings.TrimRight(expanded, "\r\n") {
		// An editor that only added a final newline did not change the
		// draft. Keep its markers, bindings and undo history intact.
		return
	}
	for _, prefix := range []string{"!", "/"} {
		if strings.HasPrefix(expanded, prefix) && !strings.HasPrefix(u.editor.Text, prefix) && strings.HasPrefix(draft, prefix) {
			draft = " " + draft
		}
	}
	ed.Set(draft)
	ed.PruneBindings()
	u.editor = ed
	u.refreshMenu()
}
