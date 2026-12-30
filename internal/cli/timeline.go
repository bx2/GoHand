package cli

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	md "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/obj"
)

const (
	pipe    = " │"
	branch  = " ├─ "
	closing = " ╰─ "
	rest    = pipe + "  "
	indent  = pipe + "    "
)

func signInLabel(c config.Config) string {
	store, _ := auth.Read()
	if store.Kind(c) == "chatgpt" {
		return "ChatGPT plan"
	}
	env := c.APIKeyEnv()
	key := "no API key"
	if os.Getenv(env) != "" {
		key = env + " in the environment"
	} else if store.Key(env) != "" {
		key = env + " saved"
	}
	endpoint, err := url.Parse(c.Base)
	if err == nil && endpoint.Host != "" {
		if c.Provider == config.Chat {
			return endpoint.Scheme + "://" + endpoint.Host + endpoint.Path + " · " + key
		}
		if strings.TrimRight(c.Base, "/") != config.OpenAI {
			key += " via " + endpoint.Host
		}
	}
	return key
}

func (u *app) welcome(w int) []string {
	drawn := w >= 33
	room := w - 3
	if drawn {
		room -= 12
	}
	parts := []string{u.c.Model, u.c.Effort}
	if u.c.Provider != config.Responses && u.c.Provider != "" {
		parts = append(parts, u.c.Provider)
	}
	if u.signIn != "" {
		parts = append(parts, u.signIn)
	}
	for len(parts) > 2 && ansi.StringWidth(strings.Join(parts, " · ")) > room {
		parts = parts[:len(parts)-1]
	}
	dir := text(u.c.Dir)
	if home, err := os.UserHomeDir(); err == nil && (dir == home || strings.HasPrefix(dir, home+"/")) {
		dir = "~" + dir[len(home):]
	}
	if n := ansi.StringWidth(dir); n > room {
		dir = "…" + ansi.TruncateLeft(dir, n-room+1, "")
	}
	rows := []string{"", bold + "GoHand" + reset + dim + "  v" + config.Version, italic + dim + "Terminal agent", "", dim + text(strings.Join(parts, " · ")), dim + dir}
	for i, line := range rows {
		prefix := "  "
		if drawn {
			prefix += mark[i] + "   "
		}
		rows[i] = strings.TrimRight(prefix+line, " ")
	}
	if !drawn {
		return rows[1:]
	}
	return rows
}

type timeline struct {
	paragraphs  []paragraph
	worker      bool
	commandRows map[int]commandNode
	width       int
	rows        []string
	runs        textRuns
	strips      []timelineStrip
	outputs     map[outputKey]timeline
	inTurn      bool
	last        string
}

func (t *timeline) gap(kind string) {
	if len(t.rows) > 0 {
		line := ""
		if t.inTurn {
			line = rule + pipe
		}
		t.rows = append(t.rows, line)
	}
	t.last = kind
}

func (t *timeline) gutter(first, next, body string) {
	for _, line := range wrapStyled(body, t.width-ansi.StringWidth(first)) {
		t.rows = append(t.rows, first+line)
		first = next
	}
}

// content, unlike gutter, exposes only the text after the prefix for copying.
func (t *timeline) content(first, next, body string) {
	col := ansi.StringWidth(first)
	for source := range strings.SplitSeq(body, "\n") {
		lines := wrapStyled(source, t.width-col)
		t.runs.wrapped(len(t.rows), col, source, lines)
		for _, line := range lines {
			t.rows = append(t.rows, first+line)
			first = next
		}
	}
}

func (t *timeline) message(body string, user bool) {
	body = text(body)
	if !user {
		t.gap("command")
		t.content(accent+bold+" › "+reset, "   ", body)
		return
	}
	t.gap("user")
	t.inTurn = true
	lines := strings.Split(body, "\n")
	omitted := -1
	if len(lines) > 12 {
		omitted = 6
		lines = append(append(lines[:6:6], fmt.Sprintf("… %d more lines", len(lines)-9)), lines[len(lines)-3:]...)
	}
	prefix := band + accent + bold + " › " + reset + band
	for i, source := range lines {
		wrapped := wrapStyled(source, t.width-3)
		if i != omitted {
			t.runs.wrapped(len(t.rows), 3, source, wrapped)
		}
		refs := referenceSpans(inlineReference.FindAllStringIndex(source, -1))
		offset := 0
		for _, line := range wrapped {
			// Word wrapping can consume spaces between rows.
			if len(refs) > 0 {
				if skip := strings.Index(source[offset:], line); skip >= 0 {
					offset += skip
				} else {
					refs = nil
				}
			}
			padding := strings.Repeat(" ", max(0, t.width-3-ansi.StringWidth(line)))
			t.rows = append(t.rows, prefix+bold+refs.paint(line, offset)+reset+band+padding+reset)
			offset += len(line)
			prefix = band + "   "
		}
	}
}

func (t *timeline) reply(reply renderedReply) {
	lines := reply.rows
	if len(lines) == 0 {
		return
	}
	prefix := branch
	if t.last == "reply" {
		prefix = rest
	}
	t.gap("reply")
	t.runs.appendAt(reply.runs, len(t.rows), 4)
	t.inTurn = true
	for row, line := range lines {
		if line == "" {
			t.rows = append(t.rows, rule+pipe)
			continue
		}
		lead := rule + prefix
		if ref := reply.refs[row]; ref != "" {
			label, _, _ := strings.Cut(ref, "/")
			lead = dim + label + " "
		}
		t.rows = append(t.rows, lead+reset+line)
		prefix = rest
	}
}

func (t *timeline) close(message string) {
	t.gap("done")
	t.gutter(rule+closing+reset, "    ", message)
	t.inTurn = false
}

func (t *timeline) contextEdit(e Item) {
	if viewed := e.Objects("viewed"); len(viewed) > 0 {
		t.gap("tool")
		var sizes []string
		for _, v := range viewed[:min(3, len(viewed))] {
			if v.Int("w") > 0 {
				sizes = append(sizes, fmt.Sprintf("%d×%d", v.Int("w"), v.Int("h")))
			} else {
				sizes = append(sizes, fmt.Sprintf("%d KB", v.Int("kb")))
			}
		}
		if len(viewed) > 3 {
			sizes = append(sizes, fmt.Sprintf("+%d", len(viewed)-3))
		}
		desc := fmt.Sprintf("Viewed %d image", len(viewed))
		if len(viewed) > 1 {
			desc += "s"
		}
		meta := ""
		if before := e.Int("tokens_before"); before > 0 && e["tokens_after_est"] != nil {
			change := e.Int("tokens_after_est") - before
			sign := "+"
			if change < 0 {
				change = -change
				sign = "-"
			}
			meta = dim + "≈" + sign + count(change) + " tokens"
		}
		t.rows = append(t.rows, header(t.width, rule+branch+accent+"◉ "+reset+desc+" · "+strings.Join(sizes, ", "), meta))
		return
	}
	t.gap("edit")
	title := "The model edited its own context"
	if e.String("when") == "between turns" {
		title = "You edited the context"
	}
	t.gutter("", "", " ◆ "+bold+title+reset+dim+" · "+reset+editNote(e))
}

func (t *timeline) note(body, color string) {
	if t.last != "command" {
		t.gap("notice")
	}
	prefix := "  "
	if t.inTurn {
		prefix = rule + rest + reset
	}
	t.content(prefix+color, prefix+color, text(body))
}

func (u *app) conversation() []string { return u.layout().rows }

// Background job completion and history replacement invalidate the cache.
// Live output and partial parallel results are drawn only in progress.
// Keys exclude draft, selection and scroll state: none affect the transcript.
type layoutKey struct {
	width, height, events                         int
	expanded, thinking, previews, busy            bool
	session, model, effort, provider, dir, signIn string
	styles                                        *md.StyleConfig
}
type layoutCache struct {
	key             layoutKey
	base            timeline
	live, reasoning string
	frame           timeline
}

func (u *app) layout() timeline {
	if u.markdown.dir != u.c.Dir {
		u.markdown = markdownCache{dir: u.c.Dir}
	}
	key := layoutKey{width: u.screen.Width, height: u.screen.Height, events: len(u.log),
		busy: u.busy(), expanded: u.expanded, thinking: u.opts.settings["thinking"] == "full", previews: u.previewsEnabled(),
		session: u.s.ID, model: u.c.Model, effort: u.c.Effort, provider: u.c.Provider, dir: u.c.Dir, signIn: u.signIn, styles: replyStyles}
	reasoning := ""
	if key.thinking && !u.quietCheck() {
		reasoning = u.reasoning
	}
	c := &u.layoutCache
	if c.key != key {
		*c = layoutCache{key: key, base: u.layoutHistory(!u.expanded)}
	} else if c.live == u.live && c.reasoning == reasoning {
		return c.frame
	}
	// The completed prefix is immutable. New frames may reuse the backing
	// space after it for the transient reply. Paint copies visible rows.
	t := c.base
	// Selection compares previously painted runs with the next frame.
	// Do not overwrite that suffix while a comparison is pending.
	if _, _, active := u.selection.bounds(); active || u.selection.dragging {
		t.runs = t.runs[:len(t.runs):len(t.runs)]
	}
	if reasoning != "" {
		t.showReasoning(reasoning)
	}
	if u.live != "" {
		t.reply(u.markdown.streaming(len(u.log), u.live, t.width-4))
	} else {
		u.markdown.stream = markdownStream{}
	}
	c.base.rows = t.rows[:len(c.base.rows)]
	c.base.runs = t.runs[:len(c.base.runs)]
	c.live, c.reasoning, c.frame = u.live, reasoning, t
	return t
}

func (t *timeline) showReasoning(body string) {
	prefix := rule + pipe + " "
	t.content(prefix+dim+italic, prefix+dim+italic, text(body))
}

// Keep log positions stable for selection, attachments, and cached replies.
// A pending check stays quiet until it reports, fails, or receives user input.
func quietCheckEnd(events []Item, start int, busy bool) int {
	for i := start + 1; i < len(events); i++ {
		e := events[i]
		switch e.String("type") {
		case "finish":
			if e["outcome"] == "silent" {
				return i
			}
			return start
		case "user":
			if !e.Bool("context_only") {
				return start
			}
		case "assistant", "interrupt", "error", "receipt", "reminder_start":
			return start
		}
	}
	if busy {
		return len(events)
	}
	return start
}

func (u *app) layoutHistory(foldAgents bool) timeline {
	return u.layoutFrom(foldAgents, nil)
}

// Only the worker view can resume with just the displayed rows: it doesn't
// use selection, image placements, paragraph anchors or folded agent groups.
type workerPrefix struct {
	events  int
	rows    []string
	last    string
	inTurn  bool
	started time.Time
}

func (u *app) layoutFrom(foldAgents bool, prefix *workerPrefix) timeline {
	w := u.screen.Width
	t := timeline{width: w, worker: prefix != nil}
	if u.commandKinds == nil {
		u.commandKinds = make(map[string]int)
	}
	// Remember hidden child toggles without retaining their rendered output.
	cacheOutput := u.expanded
	for node, toggled := range u.commandToggles {
		if toggled && node.child == 0 && node.call > 0 && node.call <= len(u.log) && u.log[node.call-1]["type"] == "tool_call" {
			cacheOutput = true
			break
		}
	}
	if !cacheOutput {
		u.outputs = outputCache{}
	} else {
		if prefix := rule + indent + dim; u.outputs.width != w || u.outputs.prefix != prefix {
			u.outputs = outputCache{width: w, prefix: prefix, blocks: make(map[outputKey]timeline)}
		}
		t.outputs = u.outputs.blocks
	}
	if u.s.ID != "" {
		t.rows = u.welcome(w)
	}
	var started time.Time
	var outcomes map[agentBlock]agentResult
	if foldAgents || u.expanded {
		if u.agentOutcomes == nil {
			u.agentOutcomes = make(map[agentBlock]agentResult)
		}
		outcomes = u.agentOutcomes
	}
	quietUntil := 0
	// A hidden wait must not suppress a visible completion notice.
	var quietEnds map[int]int
	if foldAgents {
		for i, e := range u.log {
			if e["type"] == "reminder_start" {
				if quietEnds == nil {
					quietEnds = make(map[int]int)
				}
				quietEnds[i] = quietCheckEnd(u.log, i, u.busy())
			}
		}
	}
	links := linkCommands(u.log, outcomes, quietEnds)
	// Keep call positions stable for grouping and click targets. A pending
	// call without a live foreground (e.g. after interruption) is history.
	if call := u.currentTool(); call != nil {
		if pos, ok := links.pending[call.String("id")]; (ok && pos == u.toolPos-1) || call.String("id") == "" {
			links.hide(u.toolPos - 1)
		}
	}
	for _, job := range u.jobData {
		if job.receipt != nil {
			links.hide(job.pos)
		}
	}
	first, pending := 0, len(u.log)
	if prefix != nil {
		first, started = prefix.events, prefix.started
		t.rows, t.last, t.inTurn = prefix.rows, prefix.last, prefix.inTurn
		for _, pos := range links.pending {
			pending = min(pending, pos)
		}
	}
	for pos := first; pos < len(u.log); pos++ {
		// A result can change an earlier pending command, and a new command
		// can extend the final group. Resume before either affected group.
		if prefix != nil && pos <= pending {
			*prefix = workerPrefix{pos, t.rows, t.last, t.inTurn, started}
		}
		e := u.log[pos]
		body := e.String("text")
		if pos < quietUntil && (e["type"] == "tool_call" || e["type"] == "tool_result" || e["type"] == "reasoning" || e["type"] == "compaction" || e.Bool("check_notice")) {
			continue
		}
		switch e.String("type") {
		case "command":
			t.message(body, false)
		case "reminder_start":
			quietUntil = quietEnds[pos]
			started, _ = time.Parse(time.RFC3339Nano, e.String("timestamp"))
		case "user":
			if e.Bool("context_only") {
				continue
			}
			if !e.Bool("queued") {
				started, _ = time.Parse(time.RFC3339Nano, e.String("timestamp"))
			}
			t.message(body, true)
			u.reserveImages(&t, pos, e)
		case "assistant":
			reply := u.markdown.completed(pos, body, w-4, e.Bool("anchored"))
			t.reply(reply)
			t.indexParagraphs(reply)
		case "tool_call":
			if links.hidden[pos] {
				continue
			}
			t.gap("tool")
			if shellTool(e.String("name")) {
				pos += u.shellGroup(&t, pos, links) - 1
			} else {
				if outcomes != nil {
					if n := u.agentGroup(&t, pos, links); n > 0 {
						pos += n - 1
						continue
					}
				}
				if u.expanded {
					u.outputs.agentDetail(&t, e.String("name"), obj.Spaced(e.Get("args")), branch, rest)
					continue
				}
				label := bold + text(e.String("name")) + reset + "(" + text(obj.Spaced(e.Get("args"))) + ")"
				t.outputLine(rule+branch+reset, label, min(w, 110)-5)
			}
		case "tool_result":
			if _, rendered := links.results[pos]; rendered {
				continue
			}
			if u.expanded {
				u.outputs.agentDetail(&t, "", e.String("result"), indent, indent)
			} else {
				if links.failedWait[pos] {
					t.content(rule+indent+bad, rule+indent+bad, "Agent failed or stopped · Ctrl+O for details")
				}
				t.output(e.String("result"), indent, 6)
			}
		case "shell":
			t.gap("shell")
			t.content(shellColor+bold+" ! "+reset+shellColor, shellColor+"   "+shellColor, text(e.String("command")))
			lead := "      "
			if t.inTurn {
				lead = indent
			}
			t.output(e.String("output"), lead, max(u.screen.Height-12, 20))
			if exit := e.Int("exit"); exit != 0 {
				t.rows = append(t.rows, rule+lead+bad+fmt.Sprintf("exit %d", exit))
			}
		case "reasoning":
			if u.opts.settings["thinking"] == "full" && body != "" {
				t.showReasoning(body)
			}
		case "receipt":
			t.close(good + "✓ " + dim + text(body))
		case "finish":
			if !t.inTurn {
				continue
			}
			switch e.String("outcome") {
			case "silent":
				t.inTurn = false
			case "replied", "done":
				took := "Done"
				if end, err := time.Parse(time.RFC3339Nano, e.String("timestamp")); err == nil && !started.IsZero() && !end.Before(started) {
					took = "Worked for " + elapsed(end.Sub(started))
				}
				t.close(good + "✓ " + dim + took)
			default:
				t.close(bad + text(e.String("summary")))
			}
		case "context_edit":
			t.contextEdit(e)
		case "compaction":
			label := "Summarized earlier messages"
			if e.String("method") == "trim" {
				label = "Trimmed older tool results"
			}
			t.note(label, dim)
		case "interrupt":
			t.close(bad + "Interrupted" + dim + " · tell the model what to do instead")
		case "error":
			if t.inTurn {
				t.gap("done")
				t.content(rule+closing+reset+bad, "    "+bad, text(body))
				t.inTurn = false
			} else {
				if t.last != "command" {
					t.gap("notice")
				}
				t.content("  "+bad, "  "+bad, text(body))
			}
		case "resume":
			t.gap("resume")
			t.content(dim+" ● ", dim+"   ", text(body))
		case "notice":
			if links.hidden[pos] {
				continue
			}
			completion := e.Get("agent_completion")
			task := text(completion.String("task"))
			if strings.TrimSpace(task) == "" {
				t.note(body, dim)
				continue
			}
			t.gap("notice")
			node := commandNode{call: pos + 1}
			open := u.expanded != u.commandToggles[node]
			t.groupBranch(node, open, dim+text(agentHeading(completion)))
			if open {
				t.content(rule+rest+"╰─ "+dim, rule+rest+"   "+dim, "Task: "+task)
			}
		}
	}
	if prefix != nil {
		// The tail may have grown into a new backing array.
		prefix.rows = t.rows[:len(prefix.rows)]
	}
	return t
}
