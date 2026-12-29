package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/obj"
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
	case u.quietCheck():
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
	return ansi.Truncate(animatedActivity(label+"…", now.Sub(u.started))+dim+suffix, w, "…")
}

func (u *app) backgroundLine(label, suffix string) string {
	return ansi.Truncate(warn+" ● "+label+dim+suffix, u.screen.Width, "…")
}

// Scheduled work stays visible without animating an idle terminal.
func (u *app) reminderLine() string {
	pending := u.s.State.Reminders
	if len(pending) == 0 || u.closing {
		return ""
	}
	next := pending[0].At
	for _, r := range pending[1:] {
		if r.At.Before(next) {
			next = r.At
		}
	}
	suffix := fmt.Sprintf("  %d pending · next %s local", len(pending), next.Local().Format("Jan 2 15:04:05"))
	if u.remindersPaused {
		suffix = fmt.Sprintf("  %d pending · paused", len(pending))
	}
	return u.backgroundLine(accent+"Scheduled reminders", suffix)
}

func (u *app) activityLines(now time.Time) (primary, jobs string) {
	background := func(label, suffix string) string {
		age := time.Duration(now.UnixNano())
		return u.backgroundLine(activitySweep(label, age), suffix)
	}
	switch {
	case !u.busy() && len(u.agents) > 0:
		primary = background("Background agents", "  can edit files · /subagents")
	case u.busy() || len(u.jobs) == 0 || u.closing:
		primary = u.activityLine(now)
	}
	if len(u.jobs) > 0 && !u.closing {
		jobs = background("Background jobs", fmt.Sprintf("  %d running · can edit files", len(u.jobs)))
	}
	return primary, jobs
}

func (u *app) progress(now time.Time) []string {
	primary, jobs := u.activityLines(now)
	u.activityRow, u.jobsRow = -1, -1
	var rows []string
	if primary != "" {
		u.activityRow = 0
		rows = append(rows, primary)
	}
	rows = u.appendProgress(rows, now)
	if jobs != "" {
		u.jobsRow = len(rows)
		rows = append(rows, jobs)
	}
	return rows
}

func (u *app) appendProgress(rows []string, now time.Time) []string {
	w := u.screen.Width
	if u.quietCheck() {
		return rows
	}
	if u.preview != nil && !u.closing {
		// Show the latest descriptions, not the command text. Keep room
		// for the prompt and queued messages on short terminals.
		labels, _ := u.preview["descriptions"].([]string)
		limit := min(3, max(0, u.screen.Height-7-len(u.queued)))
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
	if len(u.agents) > 0 && !u.closing {
		limit := min(3, max(0, u.screen.Height-7-len(u.queued)-len(rows)))
		for _, agent := range u.agents[:min(limit, len(u.agents))] {
			rows = append(rows, ansi.Truncate(rule+" │  "+dim+agentLine(agent), w, "…"))
		}
		if n := len(u.agents) - limit; n > 0 && limit > 0 {
			rows = append(rows, ansi.Truncate(rule+" │  "+dim+fmt.Sprintf("+%d more running", n), w, "…"))
		}
	}
	if u.running != "" {
		since := " · " + elapsed(now.Sub(u.phase))
		rows = append(rows, rule+" │  "+shellColor+"$ "+reset+ansi.Truncate(text(u.running), max(1, w-8-ansi.StringWidth(since)), "…")+dim+since)
	}
	if !u.layoutCache.frame.showsTail && u.tail != "" {
		lines := strings.Split(strings.TrimSpace(text(u.tail)), "\n")
		for _, line := range lines[max(0, len(lines)-5):] {
			rows = append(rows, rule+" │    "+dim+ansi.Truncate(line, w-8, "…"))
		}
	}
	for i, v := range u.queued {
		first, _, _ := strings.Cut(text(v.Draft), "\n")
		note := " · at the next step"
		if v.Forwarded {
			note = " · steering"
		} else if i == len(u.queued)-1 && ansi.StringWidth(first+note)+26 <= w {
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

func (t *timeline) bashLine(lead string, args Item, meta string) {
	w := t.width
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
	room := min(w, 110) - 1 - ansi.StringWidth(lead+"$ "+note+meta) - 2
	prefix := rule + lead + shellColor + "$ " + reset
	label := prefix + t.clippedText(prefix, lines[0], room)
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
		if expanded {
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
	agents map[agentBlock]timeline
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
	node                    commandNode
	args                    Item
	body, meta              string
	finished, success, live bool
}

func (t *timeline) commandChild(c commandDetail, open, last bool) {
	lead, stem := rest+"├─", rest+"│  "
	if last {
		lead, stem = rest+"╰─", rest+"   "
	}
	lead += t.markCommand(c.node, open)
	// Reserve space for the command itself before placing status inline.
	if !open && t.width >= ansi.StringWidth(lead+"$ "+c.meta)+4 {
		t.bashLine(lead, c.args, c.meta)
		return
	}
	if t.width < 12 {
		t.outputLine(rule+lead+reset, strings.SplitN(strings.TrimSpace(text(c.args.String("command"))), "\n", 2)[0], t.width-ansi.StringWidth(lead))
	} else {
		t.bashLine(lead, c.args, "")
	}
	output, status, next := stem+"│  ", stem+"╰─ ", stem+"   "
	if t.width < 18 {
		output, status, next = pipe+" ", pipe+" ", pipe+" "
	}
	if open {
		if c.live {
			t.showsTail = true
		}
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
}

func linkCommands(events []Item, outcomes map[agentBlock]agentOutcome) commandLinks {
	links := commandLinks{results: make(map[int]int), pending: make(map[string]int)}
	for i, e := range events {
		switch e.String("type") {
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
					outcome, known := outcomes[key]
					if !known {
						outcome = classifyAgentResult(name, key.body)
						outcomes[key] = outcome
					}
					if outcome == failedWait {
						if links.failedWait == nil {
							links.failedWait = make(map[int]bool)
						}
						links.failedWait[i] = true
					}
					if outcome != routineAgentResult {
						continue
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
	return links
}

// Fold adjacent shell calls together, counting each command inside a batch.
func (t *timeline) commands(events []Item, start int, links commandLinks, expanded bool, toggles map[commandNode]bool, tail string, cache map[string]int) int {
	var counts [len(kinds)]int
	n, failed := 0, 0
	running, stopped := false, false
	group := commandNode{call: start + 1}
	open := expanded != toggles[group]
	var children []commandDetail
	details := timeline{width: t.width}
	for start+n < len(events) {
		pos := start + n
		call := events[pos]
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
			kind, ok := cache[cmd]
			if !ok {
				kind = commandKind(cmd)
				cache[cmd] = kind
			}
			counts[kind]++
			done := i < len(results) && results[i] != nil
			body, meta := "", dim+"stopped"
			success, live := false, false
			if done {
				output, state, ok := shell.Parts(results[i].String("result"))
				body, meta, success = output, dim+text(state), ok
				if !ok {
					meta = bad + text(state)
					failed++
					if !open && failed <= 3 {
						details.failure(command, body, state, expanded)
					}
				}
			} else if pending && active == pos {
				running = true
				meta = accent + "running"
				if call["name"] == "bash" {
					live, body = true, tail
				}
			} else {
				stopped = true
			}
			if open {
				children = append(children, commandDetail{node: commandNode{pos + 1, i + 1}, args: command, body: body, meta: meta, finished: done, success: success, live: live})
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
		first := len(t.rows)
		marker := t.markCommand(group, open)
		t.gutter(rule+" ├─"+marker+reset, rule+rest+" "+reset, title)
		for row := first + 1; row < len(t.rows); row++ {
			t.commandRows[row] = group
		}
	}
	for i, c := range children {
		t.commandChild(c, expanded != toggles[c.node], i == len(children)-1)
	}
	t.runs.appendAt(details.runs, len(t.rows), 0)
	t.rows = append(t.rows, details.rows...)
	if !open && failed > 3 {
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

// Like expanded shell output, agent reports can be long. Cache relative
// rows so a live shell tail doesn't rewrap all previous calls and results.
func (c *outputCache) agentDetail(t *timeline, name, body string) {
	if c.agents == nil {
		c.agents = make(map[agentBlock]timeline)
	}
	key := agentBlock{name, body}
	block, ok := c.agents[key]
	if !ok {
		block.width = t.width
		if name == "" {
			block.content(rule+indent+dim, rule+indent+dim, text(body))
		} else {
			block.content(rule+branch+reset, rule+rest+reset, text(name)+"("+text(body)+")")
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

// A successful wait can still carry a failed worker's report. Only fold
// recognized, routine outcomes; older or unexpected results stay visible.
func classifyAgentResult(name, result string) agentOutcome {
	type report struct{ ID, Status string }
	switch name {
	case "spawn_agent":
		var worker report
		if json.Unmarshal([]byte(result), &worker) == nil && worker.ID != "" && worker.Status == "started" {
			return routineAgentResult
		}
	case "wait_agent":
		var reports []report
		if json.Unmarshal([]byte(result), &reports) != nil || reports == nil {
			return showAgentResult
		}
		outcome := routineAgentResult
		for _, w := range reports {
			switch w.Status {
			case "done", "running", "replied":
			case "error", "interrupted", "context_full", "stopped", "stopped_max_cost", "stopped_max_turns", "stopped_usage_limit", "stopped_refusal":
				return failedWait
			default: // Standby workers are idle, not failed.
				outcome = showAgentResult
			}
			if w.ID == "" {
				outcome = showAgentResult
			}
		}
		return outcome
	case "wait_event":
		if result == "input available" || result == "timed out" {
			return routineAgentResult
		}
	default:
		// Tool validation and execution errors conventionally start with the tool name.
		body := strings.TrimSpace(result)
		if body == "" || strings.HasPrefix(body, name+":") || strings.HasPrefix(body, name+" requires ") ||
			strings.HasPrefix(body, "unknown tool ") || strings.EqualFold(body[:min(len(body), 5)], "error") {
			return showAgentResult
		}
		return routineAgentResult
	}
	return showAgentResult
}

// Fold consecutive calls of one kind, including across hidden inbox messages
// on resume. A visible notice still occupies its original place in the log.
func (t *timeline) agentGroup(events []Item, start int, links commandLinks, busy, thinking bool) int {
	name := events[start].String("name")
	count := 0
	active := false
	pos := start
	for ; pos < len(events); pos++ {
		e := events[pos]
		if e["type"] == "user" && e.Bool("context_only") || e["type"] == "reasoning" && (!thinking || e.String("text") == "") {
			continue
		}
		if e["type"] == "tool_result" {
			if _, ok := links.results[pos]; ok {
				continue
			}
		}
		if e["type"] != "tool_call" || e["name"] != name {
			break
		}
		if _, done := links.results[pos]; !done {
			pending, ok := links.pending[e.String("id")]
			if !busy || !ok || pending != pos {
				break
			}
			active = true
		}
		count++
	}
	if count == 0 {
		return 0
	}
	var label string
	if name == "spawn_agent" {
		verb, noun := "Spawned", "agents"
		if active {
			verb = "Spawning"
		}
		if count == 1 {
			noun = "agent"
		}
		label = fmt.Sprintf("%s %d %s", verb, count, noun)
	} else if name == "wait_agent" || name == "wait_event" {
		label = "Waited for "
		if active {
			label = "Waiting for "
		}
		if name == "wait_agent" {
			label += "agents"
		} else {
			label += "input"
		}
	} else {
		label = text(name)
	}
	if name != "spawn_agent" && count > 1 {
		label += fmt.Sprintf(" ×%d", count)
	}
	if active {
		label += "…"
	} else {
		label = dim + label
	}
	t.gutter(rule+branch+reset, rule+rest+reset, label)
	return pos - start
}
