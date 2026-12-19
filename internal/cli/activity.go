package cli

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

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

func (u *app) activityLine(now time.Time) string {
	w := u.screen.Width
	label := strings.TrimSuffix(strings.ReplaceAll(text(u.activity), "\n", " "), "…")
	if u.closing {
		label = "Stopping"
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

func (u *app) progress(now time.Time) []string {
	w := u.screen.Width
	rows := []string{u.activityLine(now)}
	if u.running != "" {
		since := " · " + elapsed(now.Sub(u.phase))
		rows = append(rows, rule+" │  "+shellColor+"$ "+reset+ansi.Truncate(text(u.running), max(1, w-8-ansi.StringWidth(since)), "…")+dim+since)
	}
	if !u.expanded && u.tail != "" {
		lines := strings.Split(strings.TrimSpace(text(u.tail)), "\n")
		for _, line := range lines[max(0, len(lines)-5):] {
			rows = append(rows, rule+" │    "+dim+ansi.Truncate(line, w-8, "…"))
		}
	}
	for i, v := range u.queued {
		first, _, _ := strings.Cut(text(v.Draft), "\n")
		note := " · at the next step"
		if i == len(u.queued)-1 && ansi.StringWidth(first+note)+26 <= w {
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

func bashLine(w int, lead string, args Item, meta string) string {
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
	label := rule + lead + shellColor + "$ " + reset + ansi.Truncate(lines[0], max(1, room), "…")
	if note != "" {
		label += dim + note + reset
	}
	return header(w, label, meta)
}

func (t *timeline) output(body, lead string, keep int) {
	lines := strings.Split(strings.TrimRight(text(body), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines[0] = "(no output)"
	}
	if len(lines) > keep {
		head := keep / 2
		omitted := len(lines) - keep + 1
		lines[head] = fmt.Sprintf("… +%d lines (ctrl+o for all of it)", omitted)
		lines = append(lines[:head+1], lines[head+omitted:]...)
	}
	for _, line := range lines {
		t.rows = append(t.rows, rule+lead+dim+ansi.Truncate(line, max(1, t.width-len([]rune(lead))-1), "…"))
	}
}

func (t *timeline) failure(lead string, args Item, body, meta string) {
	t.rows = append(t.rows, bashLine(t.width, lead, args, meta))
	if body == "" {
		return
	}
	lines := strings.Split(strings.TrimRight(text(body), "\n"), "\n")
	if len(lines) > 8 {
		hint := " (ctrl+o for all of it)"
		if t.width < 56 {
			hint = " (ctrl+o)"
		}
		lines[len(lines)-8] = fmt.Sprintf("… +%d earlier lines%s", len(lines)-7, hint)
		lines = lines[len(lines)-8:]
	}
	lead += "  "
	room := max(1, t.width-ansi.StringWidth(lead)-1)
	for _, line := range lines {
		t.rows = append(t.rows, rule+lead+dim+ansi.Truncate(line, room, "…"))
	}
}

func (t *timeline) expandedCommand(lead, next string, args Item, body, meta string, finished bool) {
	t.rows = append(t.rows, bashLine(t.width, lead, args, meta))
	for _, line := range strings.Split(strings.TrimSpace(text(args.String("command"))), "\n")[1:] {
		t.rows = append(t.rows, rule+next+reset+ansi.Truncate(line, max(1, t.width-ansi.StringWidth(next)-1), "…"))
	}
	if body != "" || finished {
		t.output(body, next, 500)
	}
}

func parallelLabel(command Item, number int, color, status string) string {
	label := strings.Join(strings.Fields(text(command.String("description"))), " ")
	if label == "" {
		label = fmt.Sprintf("Command %d", number)
	}
	if color == "" {
		label = status + ": " + label
	}
	return color + label
}

func (t *timeline) parallel(events []Item, expanded bool) int {
	call := events[0]
	commands := call.Get("args").Objects("commands")
	results := call.Objects("progress")
	n := 1
	verb := "Running"
	if len(events) > 1 {
		if next := events[1]; next["type"] == "tool_result" && next["id"] == call["id"] {
			results = next.Objects("results")
			if len(results) == 0 {
				t.gutter(rule+branch, rule+rest, bad+text(next.String("result")))
				return 2
			}
			n, verb = 2, dim+"Ran"
		} else {
			verb = dim + "Stopped"
		}
	}
	failed := 0
	detail := timeline{width: t.width}
	for i, command := range commands {
		color, status := accent, "running"
		done := i < len(results) && results[i] != nil
		var body, meta string
		var ok bool
		if done {
			var state string
			body, state, ok = shell.Parts(results[i].String("result"))
			if ok {
				color, status = good, "done"
				meta = dim + text(state)
			} else {
				failed++
				color, status = bad, "failed"
				meta = bad + text(state)
			}
		} else {
			if len(events) > 1 {
				color, status = dim, "stopped"
			}
			meta = color + status
		}
		lead := detail.child(parallelLabel(command, i+1, color, status), i == len(commands)-1)
		if expanded {
			detail.expandedCommand(lead, lead+"  ", command, body, meta, done)
		} else if done && !ok && failed <= 3 {
			detail.failure(lead, command, body, meta)
		}
	}
	title := fmt.Sprintf("%s %d commands in parallel", verb, len(commands))
	if failed > 0 {
		title += bad + fmt.Sprintf(" · %d failed", failed)
	}
	t.gutter(rule+branch+reset, rule+rest+reset, title)
	t.rows = append(t.rows, detail.rows...)
	return n
}

func (t *timeline) commands(events []Item, expanded bool, tail string) int {
	var counts [len(kinds)]int
	n, failed := 0, 0
	running, stopped := false, false
	var failures timeline
	failures.width = t.width
	for n < len(events) {
		call := events[n]
		if call["type"] != "tool_call" || call["name"] != "bash" {
			break
		}
		n++
		args := call.Get("args")
		command := args.String("command")
		counts[commandKind(command)]++
		body, meta := "", dim+"stopped"
		if n < len(events) && events[n]["type"] == "tool_result" && events[n]["id"] == call["id"] {
			output, state, ok := shell.Parts(events[n].String("result"))
			n++
			body = output
			meta = dim + text(state)
			if !ok {
				meta = bad + text(state)
				failed++
				if !expanded && failed <= 3 {
					failures.failure(indent, args, body, meta)
				}
			}
		} else if n == len(events) {
			running = true
			body = tail
			meta = accent + "running"
		} else {
			stopped = true
		}
		if expanded {
			t.expandedCommand(branch, indent, args, body, meta, !running && !stopped)
			return n
		}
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
	t.gutter(rule+branch+reset, rule+rest+reset, title)
	t.rows = append(t.rows, failures.rows...)
	if failed > 3 {
		t.gutter(rule+indent, rule+indent, dim+fmt.Sprintf("… and %d more failed (ctrl+o for every command)", failed-3))
	}
	return n
}
