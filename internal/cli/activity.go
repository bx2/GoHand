package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/shell"
)

func elapsed(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %02dm", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// The title works even in terminals that ignore program status reports.
func (u *app) terminalStatus(now time.Time) (title, state, kind string) {
	label := u.s.Title
	if !u.s.Named && u.s.ID == u.titling && u.generatedTitle != "" {
		label = u.generatedTitle
	}
	if strings.TrimSpace(label) == "" {
		label = filepath.Base(u.opts.dir)
	}
	mark := ">"
	switch {
	case u.panel != nil:
		mark, state, kind = "!", "blocked", "question"
	case u.busy() && u.activity == "Waiting for ChatGPT":
		mark, state, kind = "!", "blocked", "auth"
	case u.busy() || len(u.agents)+len(u.jobs) > 0:
		mark, state = "●", "working"
		if now.UnixMilli()%2600 >= 1300 {
			mark = "○"
		}
	case u.outcome != "":
		state = u.outcome
	default:
		state = "idle"
	}
	if u.screen.NativeStatus {
		mark = ""
	} else {
		mark += " "
	}
	return "𝓖 " + mark + obj.Clip(label, 80), state, kind
}

func (u *app) quietCheck() bool { return u.checking && !u.expanded }

func (u *app) activityLine(now time.Time) string {
	w := u.screen.Width
	label := strings.TrimSuffix(strings.ReplaceAll(text(u.activity), "\n", " "), "…")
	switch {
	case u.closing:
		label = "Stopping"
	case u.checking && u.expanded == u.toolView.toggled:
		label = "Checking"
	case u.preview.String("name") == "parallel":
		label = "Preparing parallel commands"
	case u.preview != nil:
		label = "Preparing command"
	}
	suffix := "  " + elapsed(now.Sub(u.started))
	if n := (u.streamed + 2) / 4; n > 0 {
		hint := " · ↓ " + strings.ToLower(count(n)) + " tokens"
		if ansi.StringWidth(label+suffix+hint)+5 <= w {
			suffix += hint
		}
	}
	if !u.closing && ansi.StringWidth(label+suffix+" · esc to interrupt")+5 <= w {
		suffix += " · esc to interrupt"
	}
	label = ansi.Truncate(label, max(1, w-5-ansi.StringWidth(suffix)), "")
	line := animatedActivity(label+"…", now.Sub(u.started))
	if u.toolView.height > 0 {
		line = strings.Replace(line, " ● ", " ○ ", 1)
	}
	return ansi.Truncate(line+dim+suffix, w, "…")
}

func (u *app) backgroundLine(label, suffix string) string {
	return ansi.Truncate(warn+" ● "+label+dim+suffix, u.screen.Width, "…")
}

type disclosure struct {
	toggled            bool // exception to the Ctrl+O default
	row, width, height int
	pressed            cell // one-based mouse position
}

type reminderView struct {
	disclosure
	offset, overflow int
}

func (u *app) reminderDetails(limit int) []string {
	if limit <= 0 || u.expanded == u.reminderView.toggled {
		return nil
	}
	pending := slices.Clone(u.s.State.Reminders)
	slices.SortStableFunc(pending, func(a, b session.Reminder) int { return a.At.Compare(b.At) })
	var rows []string
	w := u.screen.Width
	for i, r := range pending {
		line := r.At.Local().Format("Jan 2 15:04:05") + "  " + text(r.Message)
		prefix, continuation := " ├─ ", " │  "
		if i == len(pending)-1 {
			prefix, continuation = " └─ ", "    "
		}
		for _, part := range wrapStyled(line, w-4) {
			rows = append(rows, ansi.Truncate(dim+prefix+part, w, "…"))
			prefix = continuation
		}
	}
	v := &u.reminderView
	v.overflow = max(0, len(rows)-limit)
	v.offset = min(v.offset, v.overflow)
	return rows[v.offset:min(len(rows), v.offset+limit)]
}

// Scheduled work stays visible without animating an idle terminal.
func (u *app) reminderLine() string {
	pending := u.s.State.Reminders
	suffix := fmt.Sprintf("  %d pending", len(pending))
	if u.remindersPaused {
		suffix += " · paused"
	}
	if u.expanded != u.reminderView.toggled && u.reminderView.height > 0 {
		suffix += " · local"
		if u.reminderView.overflow > 0 {
			suffix += " · scroll"
		}
		return ansi.Truncate(warn+" ○ "+accent+"Scheduled reminders"+dim+suffix, u.screen.Width, "…")
	}
	if !u.remindersPaused {
		next := pending[0].At
		for _, r := range pending[1:] {
			if r.At.Before(next) {
				next = r.At
			}
		}
		suffix += " · next " + next.Local().Format("Jan 2 15:04:05") + " local"
	}
	return u.backgroundLine(accent+"Scheduled reminders", suffix)
}

func (u *app) activityLines(now time.Time) (primary, jobs, agents string) {
	background := func(v disclosure, label, suffix string) string {
		mark := " ● "
		if v.height > 0 {
			mark = " ○ "
		}
		label = activitySweep(label, time.Duration(now.UnixNano()))
		return ansi.Truncate(warn+mark+label+dim+suffix, u.screen.Width, "…")
	}
	if u.busy() || len(u.agents)+len(u.jobs)+len(u.turns) == 0 || u.closing {
		primary = u.activityLine(now)
	}
	if len(u.agents) > 0 && !u.closing {
		agents = background(u.agentView, "Background agents", fmt.Sprintf("  %d running · can edit files · /subagents", len(u.agents)))
	}
	if len(u.jobs) > 0 && !u.closing {
		jobs = background(u.jobView, "Background jobs", fmt.Sprintf("  %d running · can edit files", len(u.jobs)))
	}
	return primary, jobs, agents
}

func (u *app) progress(now time.Time) []string {
	var details []string
	if len(u.jobs) > 0 && !u.closing && u.expanded != u.jobView.toggled {
		details = u.jobDetails()
	}
	foreground := u.appendProgress(nil, now)
	u.jobView.height = len(details)
	u.agentView.height = u.agentRowCount()
	// Queued messages follow foreground details but never fold with them.
	u.toolView.height = max(0, len(foreground)-len(u.queued)-len(u.turns))
	primary, jobs, agents := u.activityLines(now)
	var rows []string
	header := func(v *disclosure, line string) {
		v.row, v.width = -1, ansi.StringWidth(line)
		if line != "" {
			v.row = len(rows)
			rows = append(rows, line)
		}
	}
	header(&u.jobView, jobs)
	rows = append(rows, details...)
	header(&u.agentView, agents)
	rows = u.appendAgents(rows)
	header(&u.toolView, primary)
	u.jobsRow, u.activityRow = u.jobView.row, u.toolView.row
	return append(rows, foreground...)
}

func (u *app) agentRowCount() int {
	if u.expanded == u.agentView.toggled || u.closing {
		return 0
	}
	return min(4, len(u.agents), max(0, u.screen.Height-7-len(u.queued)-len(u.turns)))
}

func (u *app) agentSummary(shown int) string {
	label := fmt.Sprintf("+%d more running", len(u.agents)-shown)
	if shown == 0 {
		label = fmt.Sprintf("%d agents running", len(u.agents))
	}
	return ansi.Truncate(rule+" └─ "+dim+label, u.screen.Width, "…")
}

func (u *app) appendAgents(rows []string) []string {
	shown := u.agentView.height
	if shown == 0 {
		return rows
	}
	if shown == 4 || shown < len(u.agents) {
		shown-- // reserve the last row for the hidden count
	}
	for i, agent := range u.agents[:shown] {
		prefix := " ├─ "
		if i == len(u.agents)-1 {
			prefix = " └─ "
		}
		rows = append(rows, ansi.Truncate(rule+prefix+dim+liveAgentLine(agent, u.screen.Width-4), u.screen.Width, "…"))
	}
	if shown < len(u.agents) {
		rows = append(rows, u.agentSummary(shown))
	}
	return rows
}

func liveAgentLine(agent Item, width int) string {
	clean := func(s string) string { return strings.Join(strings.Fields(text(s)), " ") }
	task := clean(agent.String("task"))
	if task == "" {
		return clean(agentHeading(agent))
	}
	status := " · " + clean(agentStatus(agent))
	room := max(12, width-ansi.StringWidth(status))
	line := ansi.Truncate(task, room, "…") + status
	if withID := line + " · Agent " + clean(agent.String("id")); ansi.StringWidth(withID) <= width {
		return withID
	}
	return line
}

func (u *app) toolDetails(rows []string, now time.Time) []string {
	w := u.screen.Width
	call := u.currentTool()
	if call["name"] == "parallel" {
		return u.parallelDetails(call)
	}
	if call != nil && !shellTool(call.String("name")) {
		line := call.String("name") + "(" + obj.Spaced(call.Get("args")) + ")"
		return append(rows, u.detailLine(line))
	}
	if u.preview != nil && !u.closing {
		// Show the latest descriptions, not the command text. Keep room
		// for the prompt and queued messages on short terminals.
		labels, _ := u.preview["descriptions"].([]string)
		limit := min(3, max(0, u.screen.Height-7-len(u.queued)-len(u.turns)))
		for i := max(0, len(labels)-limit); i < len(labels); i++ {
			label := strings.Join(strings.Fields(text(labels[i])), " ")
			if label == "" {
				continue
			}
			if u.preview["name"] == "parallel" {
				label = fmt.Sprintf("%d. %s", i+1, label)
			}
			rows = append(rows, ansi.Truncate(rule+" │  "+dim+label, w, "…"))
		}
	}
	if u.running != "" {
		since := " · " + elapsed(now.Sub(u.phase))
		if w < 9+ansi.StringWidth(since) {
			since = ""
		}
		rows = append(rows, rule+" │  "+shellColor+"$ "+reset+ansi.Truncate(text(u.running), max(1, w-8-ansi.StringWidth(since)), "…")+dim+since)
	}
	if u.tail != "" {
		lines := strings.Split(strings.TrimSpace(text(u.tail)), "\n")
		for _, line := range lines[max(0, len(lines)-5):] {
			rows = append(rows, rule+" │    "+dim+ansi.Truncate(line, w-8, "…"))
		}
	}
	return rows
}

func (u *app) appendProgress(rows []string, now time.Time) []string {
	w := u.screen.Width
	if u.expanded != u.toolView.toggled {
		rows = u.toolDetails(rows, now)
	}
	i := -1
	for v := range u.pendingMessages {
		i++
		first, _, _ := strings.Cut(text(v.Draft), "\n")
		note := " · at the next step"
		if v.Forwarded {
			note = " · steering"
		} else if i >= len(u.queued) {
			note = " · queued turn"
			if u.turnsPaused {
				note = " · paused"
				if !u.busy() && u.editor.Text == "" {
					note += " · alt+enter resumes"
				}
			}
		}
		if !v.Forwarded && i == len(u.queued)+len(u.turns)-1 && ansi.StringWidth(first+note)+26 <= w {
			note += " · ↑ takes it back"
		}
		rows = append(rows, rule+" │  "+accent+"↳ "+dim+ansi.Truncate(first, max(12, w-8-ansi.StringWidth(note)), "…")+note)
	}
	return rows
}

func (u *app) stream(delta string) { u.streamed += utf8.RuneCountInString(delta) }

// Classify a command only for display. Writes aren't reads, even if the first
// word is 'cat'. Never interpret or run shell syntax to decide how to label it.
var (
	redirect = regexp.MustCompile(`>>?\s*([^\s>]+)`)
	writes   = regexp.MustCompile(`\btee\b|\bsed\s+(-\w+\s+)*-i|\s-(delete|exec)\b`)
	segments = regexp.MustCompile(`&&|[;|\n]`)
)

const (
	searchCmd = iota
	readCmd
	listCmd
	runCmd
)

func commandKind(command string) int {
	if writes.MatchString(command) {
		return runCmd
	}
	for _, m := range redirect.FindAllStringSubmatch(command, -1) {
		if m[1] != "/dev/null" && !strings.HasPrefix(m[1], "&") {
			return runCmd
		}
	}
	for _, seg := range segments.Split(command, -1) {
		f := strings.Fields(seg)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "cd", "export", "set", "source", ".", "pushd", "popd":
			continue
		case "git":
			if len(f) > 1 && f[1] == "grep" {
				return searchCmd
			}
		case "rg", "grep", "ag", "ack", "find", "fd":
			return searchCmd
		case "cat", "head", "tail", "less", "more", "nl", "wc", "bat":
			return readCmd
		case "ls", "tree", "du", "exa", "eza":
			return listCmd
		}
		return runCmd
	}
	return runCmd
}

var kinds = [...]struct{ active, verb, one, many string }{
	{"Searching for", "Searched for", "pattern", "patterns"}, {"Reading", "Read", "file", "files"}, {"Listing", "Listed", "directory", "directories"}, {"Running", "Ran", "shell command", "shell commands"},
}

func header(w int, label, meta string) string {
	edge := min(w, 110) - 1
	if meta == "" {
		return ansi.Truncate(label, edge, "…")
	}
	label = ansi.Truncate(label, max(6, edge-ansi.StringWidth(meta)-2), "…")
	return label + strings.Repeat(" ", max(2, edge-ansi.StringWidth(label+meta))) + meta
}

func bashLabel(args Item) (string, string) {
	lines := strings.Split(strings.TrimSpace(text(args.String("command"))), "\n")
	note := ""
	if n := len(lines) - 1; n > 0 {
		note = fmt.Sprintf(" +%d line", n)
		if n > 1 {
			note += "s"
		}
	}
	if n := args.Number("timeout_s"); n > 0 {
		note += " · timeout " + elapsed(time.Duration(n*float64(time.Second)))
	}
	return lines[0], note
}

func (t *timeline) bashLine(lead string, args Item, meta string) {
	line, note := bashLabel(args)
	t.bashHeader(lead, line, note, meta)
}

func (t *timeline) bashHeader(lead, line, note, meta string) {
	w := t.width
	room := min(w, 110) - 1 - ansi.StringWidth(lead+"$ ")
	if meta != "" {
		room -= 2 + ansi.StringWidth(meta)
	}
	// Keep the start of the command visible even if annotations need clipping.
	room = max(min(room, 12), room-ansi.StringWidth(note))
	prefix := rule + lead + shellColor + "$ " + reset
	label := prefix + t.clippedText(prefix, line, room)
	if note != "" {
		label += dim + note + reset
	}
	t.rows = append(t.rows, header(w, label, meta))
}

// Register the visible part only. Truncation markers, command metadata and
// output-omission hints are not part of the command or its output.
func (t *timeline) clippedText(prefix, line string, room int) string {
	shown := ansi.Truncate(line, max(1, room), "…")
	plain := ansi.Strip(shown)
	if shown != line {
		plain = strings.TrimSuffix(plain, "…")
	}
	t.runs = append(t.runs, textRun{row: len(t.rows), col: ansi.StringWidth(prefix), text: strings.TrimRight(plain, " "), before: "\n"})
	return shown
}

func (t *timeline) outputLine(prefix, line string, room int) {
	t.rows = append(t.rows, prefix+t.clippedText(prefix, line, room))
}

func (t *timeline) output(body, lead string, keep int) {
	lines := strings.Split(strings.TrimRight(text(body), "\n"), "\n")
	hint := -1
	if len(lines) == 1 && lines[0] == "" {
		hint = 0
		lines[0] = "(no output)"
	}
	if len(lines) > keep {
		head := keep / 2
		hint = head
		omitted := len(lines) - keep + 1
		lines[head] = fmt.Sprintf("… +%d lines (ctrl+o for all of it)", omitted)
		lines = append(lines[:head+1], lines[head+omitted:]...)
	}
	t.outputLines(lines, rule+lead+dim, hint)
}

func (t *timeline) outputLines(lines []string, prefix string, hint int) {
	room := max(1, t.width-ansi.StringWidth(prefix)-1)
	for i, line := range lines {
		if i == hint {
			t.rows = append(t.rows, prefix+ansi.Truncate(line, room, "…"))
			continue
		}
		t.outputLine(prefix, line, room)
	}
}

func (t *timeline) failure(args Item, body, state string, expanded bool) {
	t.bashLine(indent, args, bad+text(state))
	if body == "" {
		return
	}
	lines := strings.Split(strings.TrimRight(text(body), "\n"), "\n")
	omitted := -1
	if len(lines) > 8 {
		omitted = 0
		hint := " (ctrl+o for all of it)"
		if t.width < 56 {
			hint = " (ctrl+o)"
		}
		if t.worker {
			hint = ""
		} else if expanded {
			hint = " (click group)"
		}
		lines[len(lines)-8] = fmt.Sprintf("… +%d earlier lines%s", len(lines)-7, hint)
		lines = lines[len(lines)-8:]
	}
	t.outputLines(lines, rule+indent+"  "+dim, omitted)
}

// A completed command can contribute hundreds of lines on every keystroke.
// Cache its clipped rows and relative copy coordinates, never a live tail.
type outputCache struct {
	width  int
	prefix string
	blocks map[outputKey]timeline
	agents map[agentDetailKey]timeline
}

type outputKey struct{ body, lead string }

func (t *timeline) commandOutput(args Item, body, lead string, finished bool) {
	for _, line := range strings.Split(strings.TrimSpace(text(args.String("command"))), "\n")[1:] {
		t.outputLine(rule+lead+reset, line, t.width-ansi.StringWidth(lead)-1)
	}
	if !finished && body == "" {
		return
	}
	if !finished || t.outputs == nil {
		t.output(body, lead, 500)
		return
	}
	key := outputKey{body, lead}
	block, ok := t.outputs[key]
	if !ok {
		block.width = t.width
		block.output(body, lead, 500)
		t.outputs[key] = block
	}
	t.runs.appendAt(block.runs, len(t.rows), 0)
	t.rows = append(t.rows, block.rows...)
}

// Both positions are one-based; child zero identifies the group itself.
type commandNode struct{ call, child int }

func (t *timeline) markCommand(node commandNode, open bool) string {
	if t.commandRows == nil {
		t.commandRows = make(map[int]commandNode)
	}
	t.commandRows[len(t.rows)] = node
	if open {
		return "○ "
	}
	return "● "
}

type commandDetail struct {
	node              commandNode
	args              Item
	body, meta        string
	finished, success bool
}

func (t *timeline) childBranch(node commandNode, open, last bool) (lead, stem string) {
	const base = pipe + " "
	lead, stem = base+"├─", base+"│ "
	if last {
		lead, stem = base+"╰─", base+"  "
	}
	return lead + t.markCommand(node, open), stem
}

func (t *timeline) groupBranch(node commandNode, open bool, title string) {
	first := len(t.rows)
	marker := t.markCommand(node, open)
	t.gutter(rule+" ├─"+marker+reset, rule+rest+" "+reset, title)
	for row := first + 1; row < len(t.rows); row++ {
		t.commandRows[row] = node
	}
}

func (t *timeline) commandChild(c commandDetail, open, last bool) {
	lead, stem := t.childBranch(c.node, open, last)
	line, note := bashLabel(c.args)
	// Move status below the header if it would crowd out a short command.
	if !open && min(t.width, 110) >= ansi.StringWidth(lead+"$ "+note+c.meta)+3+min(12, ansi.StringWidth(line)) {
		t.bashHeader(lead, line, note, c.meta)
		return
	}
	if t.width <= 12 {
		t.outputLine(rule+lead+reset, line, t.width-ansi.StringWidth(lead))
	} else {
		t.bashHeader(lead, line, note, "")
	}
	output, status, next := stem+"│  ", stem+"╰─ ", stem+"   "
	if t.width < 18 {
		output, status, next = pipe+" ", pipe+" ", pipe+" "
	}
	if open {
		t.commandOutput(c.args, c.body, output, c.finished)
		if c.success {
			c.meta = dim + "exit 0 · " + c.meta
		}
	}
	t.gutter(rule+status, rule+next, c.meta)
}

// A slash command, notice or local shell result can arrive between a tool
// call and its result. Match by ID within the turn, without moving those rows.
type commandLinks struct {
	results    map[int]int // log index of a call -> its result, and vice versa
	pending    map[string]int
	failedWait map[int]bool
	reports    map[int][]Item
	hidden     map[int]bool // live calls and notices covered by a wait report
}

func (links *commandLinks) hide(pos int) {
	if links.hidden == nil {
		links.hidden = make(map[int]bool)
	}
	links.hidden[pos] = true
}

func linkCommands(events []Item, outcomes map[agentBlock]agentResult, quietEnds map[int]int) commandLinks {
	links := commandLinks{results: make(map[int]int), pending: make(map[string]int)}
	// Progress notifications can arrive on either side of the wait result.
	// A resumed agent can have the same task and rounded token label.
	// Consume at most one notification per report using the exact counters.
	type completion struct {
		id, status, task     string
		calls, input, output int
	}
	quietUntil := 0
	completionOf := func(d Item) completion {
		usage := d.Get("usage")
		return completion{d.String("id"), d.String("status"), d.String("task"), usage.Int("model_calls"), usage.Int("input_tokens"), usage.Int("output_tokens")}
	}
	notices := make(map[completion][]int)
	reported := make(map[completion]int)
	for i, e := range events {
		switch e.String("type") {
		case "reminder_start":
			quietUntil = quietEnds[i]
		case "notice":
			if d := e.Get("agent_completion"); d != nil {
				key := completionOf(d)
				notices[key] = append(notices[key], i)
			}
		case "tool_call":
			if shellTool(e.String("name")) || (outcomes != nil && e.String("id") != "") {
				links.pending[e.String("id")] = i
			}
		case "tool_result":
			id := e.String("id")
			if call, ok := links.pending[id]; ok {
				delete(links.pending, id)
				name := events[call].String("name")
				// Leave failures and unknown replies in the original trace.
				if !shellTool(name) {
					if e.String("name") != "" && e.String("name") != name {
						continue
					}
					key := agentBlock{name, e.String("result")}
					result, known := outcomes[key]
					if !known {
						result = classifyAgentResult(name, key.body)
						outcomes[key] = result
					}
					if result.outcome == failedWait {
						if links.failedWait == nil {
							links.failedWait = make(map[int]bool)
						}
						links.failedWait[i] = true
					}
					if result.outcome != routineAgentResult {
						continue
					}
					if len(result.reports) > 0 && call >= quietUntil {
						if links.reports == nil {
							links.reports = make(map[int][]Item)
						}
						links.reports[call] = result.reports
						for _, report := range result.reports {
							reported[completionOf(report)]++
						}
					}
				}
				links.results[call], links.results[i] = i, call
			}
		case "user":
			if !e.Bool("queued") && !e.Bool("context_only") {
				clear(links.pending)
			}
		case "interrupt", "finish", "receipt", "error":
			clear(links.pending)
		}
	}
	for key, positions := range notices {
		for _, pos := range positions[max(0, len(positions)-reported[key]):] {
			links.hide(pos)
		}
	}
	return links
}

func (u *app) hiddenForGrouping(pos int, links commandLinks) bool {
	e := u.log[pos]
	switch e["type"] {
	case "user":
		return e.Bool("context_only")
	case "reasoning":
		return u.opts.settings["thinking"] != "full" || e.String("text") == ""
	case "tool_result":
		_, linked := links.results[pos]
		return linked
	}
	return links.hidden[pos]
}

// Fold adjacent shell calls together, counting each command inside a batch.
func (u *app) shellGroup(t *timeline, start int, links commandLinks) int {
	events, expanded, toggles := u.log, u.expanded, u.commandToggles
	var counts [len(kinds)]int
	n, failed := 0, 0
	running, stopped := false, false
	group := commandNode{call: start + 1}
	open := expanded != toggles[group]
	var children []commandDetail
	details := timeline{width: t.width, worker: t.worker}
	for start+n < len(events) {
		pos := start + n
		call := events[pos]
		if u.hiddenForGrouping(pos, links) {
			n++
			continue
		}
		// A later wait can hide the notice that previously separated two groups.
		// Keep an explicitly toggled group independently clickable.
		if _, boundary := toggles[commandNode{call: pos + 1}]; n > 0 && boundary {
			break
		}
		if call["type"] != "tool_call" || !shellTool(call.String("name")) {
			break
		}
		var result Item
		used := 1
		if end, ok := links.results[pos]; ok {
			result = events[end]
			if end == pos+1 {
				used++
			}
		}
		if id := result.String("job_id"); id != "" {
			if n > 0 {
				break
			}
			t.content(rule+branch+dim, rule+rest+dim, "Sent to background · job "+text(id))
			if expanded {
				commands := []Item{call.Get("args")}
				if call["name"] == "parallel" {
					commands = call.Get("args").Objects("commands")
				}
				for _, c := range commands {
					t.bashLine(branch, c, dim+"background")
					t.commandOutput(c, "", indent, true)
				}
			}
			return used
		}
		active, pending := links.pending[call.String("id")]
		args := call.Get("args")
		commands, results := []Item{args}, []Item{result}
		if call["name"] == "parallel" {
			commands, results = args.Objects("commands"), call.Objects("progress")
			if result != nil {
				results = result.Objects("results")
				if len(results) == 0 {
					// A rejected batch ran nothing. Show the error outside the group.
					if n > 0 {
						break
					}
					t.content(rule+branch+bad, rule+rest+bad, text(result.String("result")))
					return used
				}
			}
		}
		for i, command := range commands {
			cmd := command.String("command")
			kind, ok := u.commandKinds[cmd]
			if !ok {
				kind = commandKind(cmd)
				u.commandKinds[cmd] = kind
			}
			counts[kind]++
			done := i < len(results) && results[i] != nil
			body, meta := "", dim+"stopped"
			success := false
			if done {
				output, state, ok := shell.Parts(results[i].String("result"))
				body, meta, success = output, dim+text(state), ok
				if !ok {
					meta = bad + text(state)
					failed++
					// Workers cannot expand a group to see omitted failures.
					if !open && (t.worker || failed <= 3) {
						details.failure(command, body, state, expanded)
					}
				}
			} else if pending && active == pos {
				running = true
				meta = accent + "running"
			} else {
				stopped = true
			}
			if open {
				children = append(children, commandDetail{node: commandNode{pos + 1, i + 1}, args: command, body: body, meta: meta, finished: done, success: success})
			}
		}
		n += used
	}
	var parts []string
	for i, c := range counts {
		if c == 0 {
			continue
		}
		k := kinds[i]
		if running {
			k.verb = k.active
		}
		if len(parts) > 0 {
			k.verb = strings.ToLower(k.verb)
		}
		noun := k.one
		if c > 1 {
			noun = k.many
		}
		parts = append(parts, fmt.Sprintf("%s %s%d\x1b[22m %s", k.verb, bold, c, noun))
	}
	title := strings.Join(parts, ", ")
	if running {
		title += "…"
	} else {
		title = dim + title
	}
	if failed > 0 {
		title += bad + fmt.Sprintf(" · %d failed", failed)
	}
	if stopped {
		title += dim + " · stopped"
	}
	if t.worker {
		t.gutter(rule+branch+reset, rule+rest+reset, title)
	} else {
		t.groupBranch(group, open, title)
	}
	for i, c := range children {
		t.commandChild(c, expanded != toggles[c.node], i == len(children)-1)
	}
	t.runs.appendAt(details.runs, len(t.rows), 0)
	t.rows = append(t.rows, details.rows...)
	if !open && !t.worker && failed > 3 {
		hint := "ctrl+o for every command"
		if expanded {
			hint = "click group for every command"
		}
		t.gutter(rule+indent, rule+indent, dim+fmt.Sprintf("… and %d more failed (%s)", failed-3, hint))
	}
	return n
}

func shellTool(name string) bool {
	// Shell batches have their own grouping and failure summaries.
	return name == "bash" || name == "parallel"
}

type agentBlock struct{ name, body string }
type agentDetailKey struct{ name, body, first, next string }

// Like expanded shell output, agent reports can be long. Cache relative
// rows so a live shell tail doesn't rewrap all previous calls and results.
func (c *outputCache) agentDetail(t *timeline, name, body, first, next string) {
	if c.agents == nil {
		c.agents = make(map[agentDetailKey]timeline)
	}
	key := agentDetailKey{name, body, first, next}
	block, ok := c.agents[key]
	if !ok {
		block.width = t.width
		if name == "" {
			block.content(rule+first+dim, rule+next+dim, text(body))
		} else {
			block.content(rule+first+reset, rule+next+reset, text(name)+"("+text(body)+")")
		}
		c.agents[key] = block
	}
	t.runs.appendAt(block.runs, len(t.rows), 0)
	t.rows = append(t.rows, block.rows...)
}

type agentOutcome int

const (
	showAgentResult agentOutcome = iota
	routineAgentResult
	failedWait
)

type agentResult struct {
	outcome agentOutcome
	reports []Item
}

// A successful wait can still carry a failed worker's report. Only fold
// recognized, routine outcomes; older or unexpected results stay visible.
func classifyAgentResult(name, result string) agentResult {
	type report struct{ ID, Status string }
	switch name {
	case "spawn_agent":
		var worker report
		if json.Unmarshal([]byte(result), &worker) == nil && worker.ID != "" && worker.Status == "started" {
			return agentResult{outcome: routineAgentResult}
		}
	case "wait_agent":
		var reports []Item
		if json.Unmarshal([]byte(result), &reports) != nil || reports == nil {
			return agentResult{}
		}
		outcome := routineAgentResult
		for _, w := range reports {
			switch w.String("status") {
			case "done", "running", "replied":
			case "error", "interrupted", "context_full", "stopped", "stopped_max_cost", "stopped_max_turns", "stopped_usage_limit", "stopped_refusal":
				return agentResult{outcome: failedWait}
			default: // Standby workers are idle, not failed.
				outcome = showAgentResult
			}
			if w.String("id") == "" {
				outcome = showAgentResult
			}
		}
		return agentResult{outcome, reports}
	case "wait_event":
		if result == "input available" || result == "timed out" {
			return agentResult{outcome: routineAgentResult}
		}
	default:
		// Tool validation and execution errors conventionally start with the tool name.
		body := strings.TrimSpace(result)
		if body == "" || strings.HasPrefix(body, name+":") || strings.HasPrefix(body, name+" requires ") ||
			strings.HasPrefix(body, "unknown tool ") || strings.EqualFold(body[:min(len(body), 5)], "error") {
			return agentResult{}
		}
		return agentResult{outcome: routineAgentResult}
	}
	return agentResult{}
}

// Keep the raw tool name and arguments on the child rows.
func cancelReminder(call Item) bool {
	args := call.Get("args")
	return call["name"] == "remind_self" && len(args) == 1 && args.String("key") != ""
}

func toolGroupLabel(name string, count, cancellations int, active bool) string {
	tense := func(done, running string) string {
		if active {
			return running
		}
		return done
	}
	counted := func(verb, single, plural string) string {
		if count == 1 {
			return verb + " " + single
		}
		return fmt.Sprintf("%s %d %s", verb, count, plural)
	}
	var label string
	switch name {
	case "spawn_agent":
		return counted(tense("Spawned", "Spawning"), "1 agent", "agents")
	case "send_message":
		return counted(tense("Sent", "Sending"), "a message", "messages")
	case "stop_agent":
		return counted(tense("Asked", "Asking"), "an agent", "agents") + " to stop"
	case "ask_agent":
		return counted(tense("Asked", "Asking"), "a question", "questions")
	case "list_agents":
		label = tense("Listed agents", "Listing agents")
	case "wait_agent":
		label = tense("Waited for agents", "Waiting for agents")
	case "wait_event":
		label = tense("Waited for input", "Waiting for input")
	case "session_search":
		label = tense("Searched session history", "Searching session history")
	case "cancel_job":
		return counted(tense("Requested cancellation of", "Requesting cancellation of"), "a background job", "background jobs")
	case "remind_self":
		switch cancellations {
		case 0:
			return counted(tense("Scheduled", "Scheduling"), "a reminder", "reminders")
		case count:
			return counted(tense("Requested cancellation of", "Requesting cancellation of"), "a reminder", "reminders")
		default:
			label = tense("Requested reminder changes", "Requesting reminder changes")
		}
	case "end_turn_silently":
		label = tense("Ended turn silently", "Ending turn silently")
	default:
		label = text(name)
	}
	if count > 1 {
		label += fmt.Sprintf(" ×%d", count)
	}
	return label
}

// Fold consecutive calls of one kind, including across hidden inbox messages
// on resume. A visible notice still occupies its original place in the log.
func (u *app) agentGroup(t *timeline, start int, links commandLinks) int {
	events := u.log
	group := commandNode{call: start + 1}
	open := u.expanded != u.commandToggles[group]
	var children []commandNode
	name := events[start].String("name")
	count, cancellations := 0, 0

	pos := start
	for ; pos < len(events); pos++ {
		e := events[pos]
		if u.hiddenForGrouping(pos, links) {
			continue
		}
		_, boundary := u.commandToggles[commandNode{call: pos + 1}]
		if e["type"] != "tool_call" || e["name"] != name || (pos != start && boundary) {
			break
		}
		if _, done := links.results[pos]; !done {
			break
		}
		if open {
			for i := range max(1, len(links.reports[pos])) {
				children = append(children, commandNode{pos + 1, i + 1})
			}
		}
		if cancelReminder(e) {
			cancellations++
		}
		count++
	}
	if count == 0 {
		return 0
	}
	t.groupBranch(group, open, dim+toolGroupLabel(name, count, cancellations, false))
	for i, node := range children {
		u.agentChild(t, node, links, i == len(children)-1)
	}
	return pos - start
}

func (u *app) agentChild(t *timeline, node commandNode, links commandLinks, last bool) {
	pos := node.call - 1
	call := u.log[pos]
	name := call.String("name")
	args := obj.Spaced(call.Get("args"))
	open := u.expanded != u.commandToggles[node]
	lead, stem := t.childBranch(node, open, last)
	detail := stem + "│  "
	end := stem + "╰─ "
	next := stem + "   "
	if t.width < 18 {
		detail, end, next = pipe+" ", pipe+" ", pipe+" "
	}
	if reports := links.reports[pos]; len(reports) > 0 {
		report := reports[node.child-1]
		label := strings.Join(strings.Fields(agentHeading(report)), " ")
		t.outputLine(rule+lead+dim, text(label), t.width-ansi.StringWidth(lead))
		if !open {
			return
		}
		if node.child == 1 {
			u.outputs.agentDetail(t, name, args, detail, detail)
		}
		extra := report.Without()
		if task, ok := report["task"].(string); ok {
			delete(extra, "task")
			u.outputs.agentDetail(t, "", "Task: "+task, detail, detail)
		}
		if result, ok := report["result"].(string); ok {
			delete(extra, "result")
			u.outputs.agentDetail(t, "", "Result: "+result, detail, detail)
		}
		u.outputs.agentDetail(t, "", obj.Spaced(extra), end, next)
		return
	}
	if !open {
		t.outputLine(rule+lead+dim, text(name+"("+args+")"), t.width-ansi.StringWidth(lead))
		return
	}
	u.outputs.agentDetail(t, name, args, lead, stem+"  ")
	result := "running"
	if i, ok := links.results[pos]; ok {
		result = u.log[i].String("result")
	}
	u.outputs.agentDetail(t, "", result, end, next)
}
