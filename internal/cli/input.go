package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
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

// Inspect only the resulting editor state, once per terminal read. A paste
// followed by Enter in the same batch goes straight to the normal request.
func (u *app) handleKeys(keys []string) {
	before := u.editor.Text
	for _, k := range keys {
		if u.quitting {
			return
		}
		u.key(k)
	}
	// Never touch the client while a foreground worker owns it.
	if u.busy() || u.quitting || u.a == nil || u.opts.settings["preconnect"] == false {
		return
	}
	if before == u.editor.Text {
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
	if strings.HasPrefix(k, "\x1b]") {
		u.background(k)
		return
	}
	if !strings.HasPrefix(k, "\x1b[<") {
		u.outcome = ""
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
		case termui.Esc, "?", "\x03":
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
			if !slash && u.topics.has[strings.ToLower(current[1:])] && !strings.HasPrefix(ed.Text, "!") && !u.safeTopicEdit(u.replace, current+suffix) {
				u.menu = nil
				return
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
			u.refreshMenu()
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
		u.commandToggles = nil
		u.reminderView = reminderView{}
		u.agentView = disclosure{row: -1}
		u.jobView = disclosure{row: -1}
		u.toolView = disclosure{row: -1}
		u.layoutCache = layoutCache{}
		u.commandAnchor = 0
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
		if !u.busy() {
			u.modelPicker()
		} else {
			u.show("Change model once the model is done")
		}
		return
	case "\x07":
		u.editDraft()
		return
	case "\x12":
		var values []choice
		for i := len(u.history) - 1; i >= 0; i-- {
			values = append(values, choice{Label: strings.ReplaceAll(u.history[i], "\n", " ")})
		}
		u.choose("Message history", "", values, 0, func(i int, _ string) {
			if i >= 0 && len(values) != len(u.history) {
				u.show("History changed. Open it again to select a message.")
			} else if i >= 0 {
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
	case "\x03":
		if ed.Text == "" {
			u.quit()
			return
		}
		ed.Set("")
		u.savedDraft = ""
		u.historyAt, u.historyGap = len(u.history), false
		u.menu = nil
		return
	case termui.Esc:
		if u.busy() {
			u.discardPaths(u.queued)
			u.interrupt()
			return
		}
		if ed.Key(k) {
			return
		}
		if time.Since(u.lastEsc) < time.Second {
			if ed.Text != "" {
				ed.Set("")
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
	case termui.Enter, termui.AltEnter:
		later := k == termui.AltEnter
		if later && ed.Text == "" && u.turnsPaused && !u.busy() {
			u.turnsPaused = false
			u.nextTurn()
			return
		}
		if later && (u.busy() || len(u.turns) > 0) && commandDraft(ed.Text) {
			u.show("Only messages can be queued · Enter runs a command")
			return
		}
		if !later && strings.HasSuffix(ed.Before(), "\\") {
			ed.Replace(1, "\n")
			u.refreshMenu()
			return
		}
		draft := ed.Text
		ed.Set("")
		u.savedDraft = ""
		u.menu = nil
		u.historyAt, u.historyGap = len(u.history), false
		u.scroll = 0
		u.submitMessage(draft, later)
		return
	case termui.Up:
		if n := len(u.turns); ed.Text == "" && n > 0 {
			last := u.turns[n-1]
			u.discardPaths(u.turns[n-1:])
			u.finalizeQueuedImages(&last)
			ed.Set(last.Draft)
			u.turns = slices.Delete(u.turns, n-1, n)
			if n == 1 {
				u.turnsPaused = false
			}
			return
		}
		if ed.Text == "" && u.busy() && len(u.queued) > 0 {
			n := len(u.queued) - 1
			last := u.queued[n]
			if last.ID == 0 || u.a.Unqueue(last.ID) {
				u.discardPaths(u.queued[n:])
				u.finalizeQueuedImages(&last)
				ed.Set(last.Draft)
				u.queued = slices.Delete(u.queued, n, n+1)
				if u.starting && n == 0 && last.ID != 0 {
					// No turn has started and the only prompt was withdrawn.
					// Its remaining shell results precede any resubmission.
					for _, pending := range u.a.TakePending() {
						if pending.Shell != nil {
							u.leadingShell = append(u.leadingShell, *pending.Shell)
						}
					}
				}
				for _, result := range last.following {
					u.queueShell(result)
				}
				u.dispatchReady()
			} else {
				u.show("That message is already on its way.")
			}
			return
		}
	}
	if data, pasted := strings.CutPrefix(k, termui.Paste); pasted {
		u.paste(data)
	} else if !ed.Key(k) {
		switch k {
		case termui.Up, "\x10":
			if u.historyAt == len(u.history) && len(u.history) > 0 && !u.historyGap {
				u.savedDraft = ed.Text
			}
			if u.historyAt > 0 {
				u.historyGap = false
				u.historyAt--
				u.recall(u.historyAt)
			}
			// Autocomplete would take the next arrow key away from history.
			return
		case termui.Down, "\x0e":
			if u.historyAt < len(u.history) || u.historyGap {
				if !u.historyGap {
					u.historyAt++
				}
				u.historyGap = false
				if u.historyAt == len(u.history) {
					ed.Set(u.savedDraft)
					u.savedDraft = ""
				} else {
					u.recall(u.historyAt)
					return
				}
			}
		}
	}
	u.refreshMenu()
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
	path, explicit := strings.CutPrefix(word[1:], "./")
	query := strings.ToLower(path)
	var topics, files []choice
	var collisions map[string]bool
	if !explicit && !strings.HasPrefix(before, "!") {
		topics = u.topics.matches(u.log, query)
		collisions = u.topics.has
	}
	// The sorted file index can have more than 100 substring matches before the exact path.
	exact := false
	if !strings.HasSuffix(path, "/") {
		_, exact = slices.BinarySearch(u.files, path)
		if exact && collisions[query] {
			files = append(files, choice{Label: "@./" + path})
		} else if exact {
			u.menu = append(u.menu, choice{Label: word})
		}
	}
	for _, f := range u.files {
		if exact && f == path {
			continue
		}
		name := strings.ToLower(f)
		if !strings.Contains(name, query) {
			continue
		}
		if explicit || collisions[name] {
			f = "./" + f
		}
		files = append(files, choice{Label: "@" + f})
		if len(files) == 100 {
			break
		}
	}
	// Keep both kinds visible even in a long conversation or large repository.
	n := min(3, len(topics))
	u.menu = append(u.menu, topics[:n]...)
	u.menu = append(u.menu, files...)
	u.menu = append(u.menu, topics[n:]...)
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

// A leading slash can name a file rather than a command. Use the same
// lowercased token in submission and asynchronous draft cleanup.
func slashPath(cmd string) bool {
	return strings.Contains(cmd[1:], "/") || files.Exists(cmd)
}

func commandDraft(text string) bool {
	if !strings.HasPrefix(text, "/") {
		return strings.HasPrefix(text, "!")
	}
	cmd, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	return !slashPath(strings.ToLower(cmd))
}

func (u *app) rememberInput(raw string) {
	u.history = append(u.history, raw)
	u.historyAt, u.historyGap = len(u.history), false
}

func (u *app) submit(raw string) { u.submitMessage(raw, false) }

func (u *app) submitMessage(raw string, later bool) {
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
	modelText := raw
	if !literal && strings.HasPrefix(v, "/") {
		if u.slash(cmd, rest) {
			return
		}
		if expanded, ok := config.Expand(u.c, v); ok {
			modelText = expanded
		} else if !slashPath(cmd) {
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
	// A collapsed paste can also contain a recalled marker. Check the
	// expanded input, but keep the original draft editable on failure.
	if len(u.images) != 0 {
		expanded := u.expandPastes(modelText)
		if u.checkDraftImages(expanded, false) != expanded {
			u.editor.Set(u.checkDraftImages(raw, false))
			u.show("Image unavailable. Reattach it before sending.")
			return
		}
	}
	modelText = u.expandPastes(modelText)
	if expanded := u.expandPastes(raw); expanded != raw {
		if !strings.HasPrefix(raw, "/") {
			expanded = literalDraft(expanded)
		}
		raw = expanded
	}
	msg := u.compose(modelText)
	msg.SubmittedAt = time.Now()
	if !preparingImages(msg.Images) && !finalizeImages(&msg, &raw) {
		return
	}
	if imageMarker.MatchString(raw) {
		if u.historyImages == nil {
			u.historyImages = make(map[int][]Item)
		}
		u.historyImages[len(u.history)] = msg.Images
	}
	u.rememberInput(raw)
	if later && (u.busy() || len(u.turns) > 0) {
		u.turns = append(u.turns, queuedMessage{Draft: raw, QueuedInput: agent.QueuedInput{Message: msg}})
		return
	}
	u.sendMessage(raw, msg)
}

func (u *app) sendMessage(raw string, msg agent.Message) {
	if u.busy() || preparingImages(msg.Images) {
		u.queue(raw, msg)
		if !u.busy() {
			u.starting = true
			u.waitForImages()
		}
		return
	}
	u.addUser(Item{"text": strings.TrimSpace(raw), "attachments": msg.Images})
	u.startTurn(msg)
}

func (u *app) queue(draft string, msg agent.Message) {
	u.queued = append(u.queued, queuedMessage{Draft: draft, QueuedInput: agent.QueuedInput{Message: msg}})
	u.dispatchReady()
}

func (u *app) userShell(s string) {
	share := !strings.HasPrefix(s, "!!")
	command := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "!"), "!"))
	if command == "" {
		return
	}
	c := u.c
	c.Shell = nil
	origin := u.s
	file := origin.File(".shell-" + files.ID(4))
	run := func(ctx context.Context) completion {
		r, err := shell.Run(ctx, c, "", command, file, 86400)
		os.Remove(file)
		return func() queueAction {
			// A background command may outlive its turn and the selected session.
			active := u.s.ID == origin.ID
			if err != nil {
				if active {
					u.show("stopped: " + command)
				}
				return restoreDraft
			}
			out := obj.Truncate(r.Output, c.OutputLimit, "\n…[output truncated]…\n")
			result := agent.ShellOutput{Command: command, Output: out, Exit: r.Code}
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
				if err != nil {
					return restoreDraft
				}
				if a, err := agent.New(origin, cfg); err == nil {
					_ = a.ShareShell(result)
				}
				return restoreDraft
			}
			later := "with your next message"
			if u.busy() {
				u.queueShell(result)
				later = "at its next step"
			} else {
				if err := u.a.ShareShell(result); err != nil {
					u.error(err)
					return restoreDraft
				}
				u.s = u.a.Session
			}
			u.say("The model will see this output " + later + " (!! runs without sharing).")
			return sendQueued
		}
	}
	if u.busy() {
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

func (u *app) expandPastes(draft string) string {
	if len(u.pastes) == 0 {
		return draft
	}
	return replaceUnquoted(draft, draftMarker, func(key string) string {
		if body, ok := u.pastes[key]; ok {
			return body
		}
		return key
	})
}

// Collect only at editor eviction boundaries, not on every keystroke.
// A restored prompt can still name live bindings; unresolved history
// entries have their own authoritative attachment references instead.
func (u *app) pruneDrafts() {
	if len(u.pastes)+len(u.images) == 0 {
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
	mark(u.savedDraft)
	for m := range u.pendingMessages {
		mark(m.Draft)
		for _, part := range m.Images {
			if marker, ok := part["image_url"].(pendingImage); ok && marker != "" {
				mark(string(marker))
			}
		}
	}
	for i, h := range u.history {
		if parts, unresolved := u.historyImages[i]; (!unresolved || preparingImages(parts)) && strings.Contains(h, "[Image #") {
			mark(h)
		}
	}
	for k := range u.images {
		if !keep[k] {
			delete(u.images, k)
			delete(u.thumbnails, k)
		}
	}
	if len(u.uploads) > 1 {
		running := u.uploads[0]
		u.uploads = slices.DeleteFunc(u.uploads, func(job *imageUpload) bool {
			return job != running && job.marker != "" && !keep[job.marker]
		})
	}
	for k := range u.pastes {
		if !keep[k] {
			delete(u.pastes, k)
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
		key := u.newPasteKey(data, lines)
		u.pastes[key] = data
		data = key + " "
	}
	u.editor.Insert(text(data))
}

func (u *app) newPasteKey(data string, lines int) string {
	// Unlike saved images, recalled text has no separate attachment list
	// to distinguish a literal marker from a live binding.
	texts := append(u.draftTexts(), data)
	reserve := func(text string) {
		if strings.Contains(text, "[Pasted text #") {
			texts = append(texts, text)
		}
	}
	u.editor.VisitHistory(reserve)
	for _, prompt := range u.history {
		reserve(prompt)
	}
	return unusedDraftKey(texts, func() string {
		u.nextPaste = max(u.nextPaste, len(u.pastes)) + 1
		return fmt.Sprintf("[Pasted text #%d +%d lines]", u.nextPaste, lines)
	})
}

func (u *app) addImage(data []byte) {
	if u.inQuote() {
		u.show("Move outside the quote to attach an image")
		return
	}
	resize, err := model.PlanResize(data, u.c.ImageLimit)
	if err != nil {
		u.show(err.Error())
		return
	}
	u.menu = nil
	if resize == nil {
		u.editor.Insert(u.bindImage(model.DataURL(data)) + " ")
		return
	}
	key := u.bindImage("")
	u.editor.Insert(key + " ")
	u.scheduleImage(resize, key, "", nil)
}

func (u *app) bindImage(url string) string {
	if u.images == nil {
		u.images = map[string]string{}
	}
	key := unusedDraftKey(u.draftTexts(), func() string {
		u.nextImage = max(u.nextImage, len(u.images)) + 1
		return fmt.Sprintf("[Image #%d]", u.nextImage)
	})
	u.images[key] = url
	return key
}

// Escape can combine queued prompts with the current draft. Never turn a
// pre-existing literal in any of those texts into a reference to a new paste.
func (u *app) draftTexts() []string {
	texts := []string{u.editor.Text, u.savedDraft}
	for q := range u.pendingMessages {
		texts = append(texts, q.Draft, q.Text)
	}
	for _, paste := range u.pastes {
		texts = append(texts, paste)
	}
	return texts
}

func unusedDraftKey(texts []string, next func() string) string {
	key := next()
	if !slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, key) }) {
		return key
	}
	occupied := map[string]bool{}
	for _, draft := range texts {
		for _, marker := range draftMarker.FindAllString(draft, -1) {
			occupied[marker] = true
		}
	}
	for occupied[key] {
		key = next()
	}
	return key
}

func (u *app) recall(index int) {
	// The submitted slots can still change if decoding fails. Keep their
	// association with history until dispatch finalizes the message.
	if parts := u.historyImages[index]; preparingImages(parts) || u.stagedSlots(parts) {
		draft := u.history[index]
		m := agent.Message{Text: draft, Images: parts}
		if finalizeImages(&m, &draft) {
			u.editor.Set(u.restorePrompt(draft, m.Images))
		} else {
			u.editor.Set("")
		}
		return
	}
	if attachments, ok := u.historyImages[index]; ok {
		// Draft bindings live until the session switches. Resolve only on
		// first recall, without modifying the visible conversation.
		u.history[index] = u.restorePrompt(u.history[index], attachments)
		delete(u.historyImages, index)
	} else {
		// Validate again without overwriting the retryable history.
		u.editor.Set(u.checkDraftImages(u.history[index], true))
		return
	}
	u.editor.Set(u.history[index])
}

func (u *app) checkDraftImages(draft string, verify bool) string {
	if len(u.images) == 0 || !strings.Contains(draft, "[Image #") {
		return draft
	}
	checked := map[string]string{}
	return replaceUnquoted(draft, imageMarker, func(key string) string {
		if result, ok := checked[key]; ok {
			return result
		}
		checked[key] = key
		if ref := u.images[key]; ref != "" && !strings.HasPrefix(ref, "data:image/") {
			if verify {
				if _, _, err := model.Attachment(u.s.Path, ref); err != nil {
					checked[key] = "[reattach image]"
				}
			} else if model.SnapshotMissing(u.s.Path, ref) {
				checked[key] = "[reattach image]"
			}
		}
		return checked[key]
	})
}

// Marker numbers belong to a draft, not to the session. compose saves
// unique markers in first-use order, before any file path attachments.
func (u *app) restorePrompt(text string, attachments []Item) string {
	bindings := map[string]string{}
	var keys []string
	var fresh []int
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
			if pending, ok := attachments[i]["image_url"].(pendingImage); ok && string(pending) == key {
				bindings[key] = key
				continue
			}
			ref := attachments[i].String("image_url")
			// A live inline draft already owns the bytes. A snapshot can
			// disappear, even when the marker is still bound to its URL.
			bound := sameImageRef(u.images[key], ref)
			if !bound || !strings.HasPrefix(ref, "data:image/") {
				if _, _, err := model.Attachment(u.s.Path, ref); err != nil {
					continue
				}
			}
			if bound {
				bindings[key] = key
			} else {
				fresh = append(fresh, i)
			}
		}
		// Do not mistake a newly allocated marker for an existing one
		// when two different slots point to the same snapshot.
		for _, i := range fresh {
			bindings[keys[i]] = u.bindImage(attachments[i].String("image_url"))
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
	m := agent.Message{Text: v}
	v = unquoted(v)
	seen := map[string]bool{}
	// A pending candidate might still fail. Capture at most one spare set
	// now, rather than reopening changed files after a resize fails.
	full := func() bool {
		if len(seen) == 2*maxAttachments {
			u.show(fmt.Sprintf("Only the first %d image candidates were considered.", len(seen)))
			return true
		}
		if readyCount(m.Images) == maxAttachments {
			u.show(fmt.Sprintf("Only %d images can be attached per message.", maxAttachments))
			return true
		}
		return false
	}
	for _, marker := range imageMarker.FindAllString(v, -1) {
		url, bound := u.images[marker]
		if !bound || seen[marker] {
			continue
		}
		if full() {
			break
		}
		seen[marker] = true
		m.Images = append(m.Images, u.pastePart(marker, url))
	}
	for _, raw := range imageName.FindAllString(v, -1) {
		path := u.imagePath(raw)
		if path == "" || seen[path] {
			continue
		}
		if full() {
			break
		}
		seen[path] = true
		part, err := u.pathImage(path, raw, m.Images)
		if err != nil {
			u.say(raw + " was not attached (" + err.Error() + ")")
			continue
		}
		m.Images = append(m.Images, part)
		if readyCount(m.Images) == maxAttachments {
			break
		}
	}
	return m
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

func (u *app) editDraft() {
	f, err := os.CreateTemp("", "gohand-*.md")
	if err != nil {
		u.error(err)
		return
	}
	defer os.Remove(f.Name())
	expanded := u.expandPastes(u.editor.Text)
	_, err = f.WriteString(expanded)
	if err := errors.Join(err, f.Close()); err != nil {
		u.error(err)
		return
	}
	if err := u.edit(f.Name()); err != nil {
		u.error(err)
		return
	}
	edited, err := os.ReadFile(f.Name())
	if err != nil {
		u.error(err)
		return
	}
	draft := strings.TrimRight(string(edited), "\r\n")
	for _, prefix := range []string{"!", "/"} {
		if strings.HasPrefix(expanded, prefix) && !strings.HasPrefix(u.editor.Text, prefix) && strings.HasPrefix(draft, prefix) {
			draft = " " + draft
		}
	}
	u.editor.Set(draft)
	u.refreshMenu()
}
