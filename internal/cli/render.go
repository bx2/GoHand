package cli

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/obj"
	"gohand/internal/termui"
)

const (
	reset     = "\x1b[0m"
	bold      = "\x1b[1m"
	italic    = "\x1b[3m"
	underline = "\x1b[4m"
)

var accent, dim, rule, good, bad, warn, shellColor, band string
var fastColor, ultraColor string

type paletteColors struct{ accent, dim, rule, good, bad, warn, code, shell, band int }

var mark [6]string

func palette(light bool) {
	colors := paletteColors{141, 247, 240, 78, 203, 215, 111, 204, 235}
	gradient := [...]int{214, 208, 204, 169, 141, 69}
	if light {
		colors = paletteColors{63, 242, 249, 29, 160, 94, 26, 161, 254}
		gradient = [...]int{172, 166, 203, 168, 98, 32}
	}
	noColor := os.Getenv("NO_COLOR") != ""
	color := func(role, index int) string {
		if noColor {
			return ""
		}
		return fmt.Sprintf("\x1b[%d;5;%dm", role, index)
	}
	accent, dim, rule = color(38, colors.accent), color(38, colors.dim), color(38, colors.rule)
	good, bad, warn = color(38, colors.good), color(38, colors.bad), color(38, colors.warn)
	shellColor, band = color(38, colors.shell), color(48, colors.band)
	fastColor, ultraColor = color(38, 220), color(38, 208)
	if light {
		fastColor, ultraColor = color(38, 136), color(38, 166)
	}
	if !noColor {
		activityPalette(light, colors)
	}
	replyStyles = markdownStyles(colors, light, noColor)
	for i, line := range [...]string{
		"  ⣠⣴⣶⣦⣄",
		"⢠⣾⠟⠉⠉⠉⠻⠃",
		"⣼⡏",
		"⢻⣇  ⠸⠿⠿⣿⡟",
		"⠘⢿⣦⣀⣀⣀⣴⡿⠃",
		"  ⠙⠻⠿⠟⠋",
	} {
		mark[i] = color(38, gradient[i]) + line + reset + strings.Repeat(" ", 9-ansi.StringWidth(line))
	}
}

func (u *app) appearance() {
	s := u.opts.settings.String("theme")
	bg := strings.Split(os.Getenv("COLORFGBG"), ";")
	n, _ := strconv.Atoi(bg[len(bg)-1])
	auto := s != "light" && s != "dark"
	palette(s == "light" || auto && (n == 7 || n == 15))
	if auto {
		fmt.Print("\x1b]11;?\x07")
	}
	u.screen.Reset()
}

var bgColor = regexp.MustCompile(`rgb:([[:xdigit:]]+)/([[:xdigit:]]+)/([[:xdigit:]]+)`)

func (u *app) background(response string) {
	if theme := u.opts.settings.String("theme"); theme == "light" || theme == "dark" {
		return
	}
	m := bgColor.FindStringSubmatch(response)
	if len(m) != 4 {
		return
	}
	brightness := 0.
	for i, part := range m[1:] {
		v, _ := strconv.ParseUint(obj.Clip(part, 4), 16, 64)
		brightness += []float64{.2126, .7152, .0722}[i] * float64(v) / float64(int(1)<<(4*min(4, len(part)))-1)
	}
	palette(brightness > .5)
	u.screen.Reset()
}

// Treat the output of a command or model as text, never as terminal controls.
func text(s string) string { return safe(strings.ReplaceAll(ansi.Strip(s), "\t", "    ")) }

var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func wrapStyled(s string, w int) []string {
	lines := strings.Split(ansi.Wrap(s, max(1, w), ""), "\n")
	if len(lines) < 2 || !strings.Contains(s, "\x1b") {
		return lines
	}
	active := ""
	for i, line := range lines {
		lines[i] = active + line
		for _, seq := range sgr.FindAllString(line, -1) {
			if seq == reset {
				active = ""
			} else {
				active += seq
			}
		}
	}
	return lines
}

var shortcuts = [][2]string{{"/", "commands"}, {"@", "file or topic"}, {"!", "shell command"}, {"enter", "send or steer"}, {"cmd+enter", "send or steer"}, {"shift+enter", "new line"}, {"alt+enter", "queue a turn"}, {"ctrl+c", "clear or quit"}, {"↑ ↓", "history"}, {"ctrl+r", "search history"}, {"ctrl+g", "edit in $EDITOR"}, {"alt+p", "switch model"}, {"alt+< >", "adjust effort"}, {"alt+; '", "adjust speed"}, {"alt+- =", "context window"}, {"esc", "stop the model"}, {"esc esc", "rewind, or clear"}, {"ctrl+o", "command output"}, {"ctrl+v", "paste an image"}, {"pgup pgdn", "scroll"}, {"ctrl+f", "search"}, {"alt+↑ ↓", "your messages"}, {"ctrl+l", "redraw"}, {"ctrl+d", "quit"}}

func (u *app) shortcutRows() []string {
	cols := min(3, max(1, (u.screen.Width-1)/31))
	n := (len(shortcuts) + cols - 1) / cols
	capacity := u.screen.Height - 5
	if u.busy() {
		capacity -= 2
	}
	capacity = max(2, capacity)
	if n > capacity {
		capacity--
	}
	u.pages = (n + capacity - 1) / capacity
	u.page = max(0, min(u.pages-1, u.page))
	var rows []string
	for i := u.page * capacity; i < min(n, (u.page+1)*capacity); i++ {
		line := ""
		for c := 0; c < cols && i+c*n < len(shortcuts); c++ {
			pair := shortcuts[i+c*n]
			line += fmt.Sprintf("%s  %-12s%s%-17s", accent, pair[0], dim, pair[1])
		}
		rows = append(rows, line)
	}
	if u.pages > 1 {
		rows = append(rows, fmt.Sprintf(" %s%d/%d · ↑↓ more · esc close", dim, u.page+1, u.pages))
	}
	return rows
}

// Keep whole presets short without rounding a custom window to a different
// size. Decimal multiples take priority, and exact binary sizes common in
// model catalogs use 1024-token units.
func windowLabel(tokens int) string {
	switch {
	case tokens >= 1000 && tokens%1000 == 0:
		if tokens >= 1_000_000 {
			return strconv.FormatFloat(float64(tokens)/1e6, 'f', -1, 64) + "m"
		}
		return strconv.Itoa(tokens/1000) + "k"
	case tokens >= 1024 && tokens%1024 == 0:
		if tokens%1_048_576 == 0 {
			return strconv.Itoa(tokens/1_048_576) + "m"
		}
		return strconv.Itoa(tokens/1024) + "k"
	default:
		return strconv.Itoa(tokens)
	}
}

func (u *app) footer() string {
	w := u.screen.Width
	model := "  " + text(u.c.Model)
	effort := ""
	if icon := u.effortIcon(u.c.Effort); icon != "" {
		if u.c.Persistent() {
			icon = accent + icon + dim
		}
		effort = " · " + icon
	}
	badge := ""
	if u.c.Accelerated() {
		badge = fastColor + "⚡"
		if u.c.Speed() == "ultrafast" {
			badge = ultraColor + "🚀"
		}
		badge = " · " + badge + reset
	}
	// Keep the icons together when shortening a long model name. On the
	// smallest screens, keep the paid speed ahead of the effort icon.
	modelLabel := func(room int) string {
		if n := ansi.StringWidth(effort); room-n >= 4 {
			return ansi.Truncate(model, room-n, "…") + effort
		}
		return ansi.Truncate(model, max(0, room), "…")
	}
	left := modelLabel(w-2-ansi.StringWidth(badge)) + badge
	hint, shortHint := "", ""
	switch {
	case u.searching:
		got := "type to search"
		if u.find.Text != "" {
			got = "no match"
			if u.matches > 0 {
				got = fmt.Sprintf("%d of %d", u.match, u.matches)
			}
		}
		hint = accent + got + dim + " · enter/n older · N newer · esc close"
	case u.flash != "":
		hint = warn + text(u.flash)
	case u.editor.Vim && u.editor.Normal:
		shortHint = accent + "-- NORMAL --" + dim
		hint = shortHint + " · i or a to type"
	case strings.HasPrefix(u.editor.Text, "!"):
		hint = shellColor + bold + "! shell" + reset + dim + " · the model sees the output · !! keeps it private"
		shortHint = shellColor + "!" + dim + " model sees output · !! private"
	}
	m := u.s.State
	size, right := "", ""
	if window := u.c.Window; window > 0 {
		used := m.Context
		if u.estimate > 0 {
			used = u.estimate
		}
		size = windowLabel(window)
		ratio := float64(max(0, min(used, window))) / float64(window)
		right = fmt.Sprintf("▤ %.0f%%/%s", ratio*100, size)
	}
	if shortHint != "" && ansi.StringWidth(left+hint+right)+3 > w-4 {
		hint = shortHint
	}
	if hint != "" && ansi.StringWidth(left+hint+right)+3 <= w-4 {
		left += reset + "   " + hint
	} else if u.flash != "" || u.searching {
		return ansi.Truncate("  "+hint, w, "…")
	} else if size != "" && ansi.StringWidth(left+right) > w-4 {
		room := w - 4 - ansi.StringWidth(badge+right)
		if room < 4 {
			right = size
			room = w - 4 - ansi.StringWidth(badge+right)
		}
		if room < 4 {
			left = strings.TrimPrefix(badge, " · ")
		} else {
			left = modelLabel(room) + badge
		}
	}
	room := w - 4 - ansi.StringWidth(left)
	if ansi.StringWidth(right) > room {
		return dim + ansi.Truncate(left, w-2, "…")
	}
	add := func(field string) {
		if field == "" {
			return
		}
		if right != "" {
			field = " · " + field
		}
		if ansi.StringWidth(right+field) <= room {
			right += field
		}
	}
	r := m.LastResponse
	if r.FirstTextMS > 0 {
		add("⚡ " + latency(r.FirstTextMS))
	} else if r.FirstPreviewMS > 0 {
		add("⚒ " + latency(r.FirstPreviewMS))
	}
	if percent := cachePercent(r); percent != "" {
		add("♻ " + percent)
	}
	if m.Known && m.Cost >= .01 {
		add(u.s.Cost())
	}
	const shortcuts = "   ? for shortcuts"
	if hint == "" && ansi.StringWidth(shortcuts+right) <= room {
		left += reset + dim + shortcuts
	}
	gap := w - 2 - ansi.StringWidth(left+right)
	return dim + left + reset + strings.Repeat(" ", gap) + dim + right
}

func (u *app) menuRows(h int) []string {
	w := u.screen.Width
	n := max(1, min(8, h-1))
	start := max(0, min(len(u.menu)-n, u.menuAt-n/2))
	size := 0
	for _, v := range u.menu {
		size = max(size, ansi.StringWidth(v.Label)+3)
	}
	size = min(size, 40, w-4)
	var rows []string
	for i := start; i < min(len(u.menu), start+n); i++ {
		row := u.menu[i]
		prefix, desc := "   ", dim
		if i == u.menuAt {
			prefix, desc = accent+" ❯ "+bold, accent
		}
		label := ansi.Truncate(text(row.Label), size-1, "…")
		line := prefix + label + strings.Repeat(" ", max(0, size-ansi.StringWidth(label))) + reset
		if room := w - size - 4; room >= 12 {
			line += desc + ansi.Truncate(text(row.Hint), room, "…")
		}
		rows = append(rows, line)
	}
	if len(u.menu) > n {
		rows = append(rows, fmt.Sprintf("%s   %d of %d · ↑↓ for more", dim, u.menuAt+1, len(u.menu)))
	}
	return rows
}

func (u *app) cursorStyle() termui.CursorStyle {
	if !u.editor.Vim || u.searching || u.panel != nil {
		return termui.CursorDefault
	}
	if u.editor.Normal {
		return termui.CursorBlock
	}
	return termui.CursorBar
}

// Accept compact revisions for display as well as the canonical @A07/v2.
var inlineReference = regexp.MustCompile(`\[(?:Image #\d+|[A-Za-z][A-Za-z0-9]{2}(?:/?v[1-9]\d*)?)\]|@[A-Za-z][A-Za-z0-9]{2}(?:/v[1-9]\d*)?\b`)

func findReferences(s string) referenceSpans {
	spans := inlineReference.FindAllStringIndex(s, -1)
	return slices.DeleteFunc(spans, func(span []int) bool {
		start, end := span[0], span[1]
		if s[start] != '@' {
			return false
		}
		// Avoid matching email domains and prefixes of file paths.
		if start > 0 && !strings.ContainsRune(" \t\n([", rune(s[start-1])) {
			return true
		}
		if end == len(s) {
			return false
		}
		if s[end] == '.' {
			end++
		}
		return end < len(s) && !strings.ContainsRune(" \t\n,;:!?)]", rune(s[end]))
	})
}

type referenceSpans [][]int

// Clip to this row so a wrapped reference never colors the next prompt or padding.
func (refs referenceSpans) paint(line string, offset int) string {
	if len(refs) == 0 || accent == "" {
		return line
	}
	i := sort.Search(len(refs), func(i int) bool { return refs[i][1] > offset })
	var b strings.Builder
	at := 0
	for _, span := range refs[i:] {
		if span[0] >= offset+len(line) {
			break
		}
		start, end := max(0, span[0]-offset), min(len(line), span[1]-offset)
		b.WriteString(line[at:start])
		b.WriteString(accent)
		b.WriteString(line[start:end])
		b.WriteString("\x1b[39m") // retain bold and the message background
		at = end
	}
	if at == 0 {
		return line
	}
	b.WriteString(line[at:])
	return b.String()
}

// Keep one unstyled wrap, not a slice entry for every newline in a large
// recalled prompt. Only the visible rows need to be split and painted.
type draftLayout struct {
	raw, wrapped, marker string
	refs                 referenceSpans
	width, at, cursor    int
	sanitized            bool
}

func wrapDraft(raw string, w int) draftLayout {
	s := text(raw)
	d := draftLayout{raw: raw, width: w, at: -1, sanitized: s != raw}
	switch {
	case strings.HasPrefix(raw, "!!"):
		d.marker = "!!"
	case strings.HasPrefix(raw, "!"):
		d.marker = "!"
	default:
		d.wrapped = ansi.Hardwrap(s, w-2, true)
		// Shift source offsets past soft newlines inserted by Hardwrap.
		d.refs = findReferences(s)
		pos, added := 0, 0
		for _, span := range d.refs {
			for i, boundary := range span {
				for pos < boundary && pos+added < len(d.wrapped) {
					if d.wrapped[pos+added] == '\n' && s[pos] != '\n' {
						added++
					} else {
						pos++
					}
				}
				span[i] += added
			}
		}
		return d
	}
	// The shell marker replaces the prompt, so the first row is wider.
	first, more, ok := strings.Cut(s, "\n")
	first = d.marker + " " + first[len(d.marker):]
	head := ansi.Truncate(first, w, "")
	d.wrapped = head
	if len(head) < len(first) {
		d.wrapped += "\n" + ansi.Hardwrap(first[len(head):], w-2, true)
	}
	if ok {
		d.wrapped += "\n" + ansi.Hardwrap(more, w-2, true)
	}
	return d
}

// Map an editor byte offset into the wrap. Only explicit newlines consume
// a byte of the prefix; a soft break immediately after the cursor doesn't.
func (d *draftLayout) cursorOffset(at int) int {
	if at == len(d.raw) {
		return len(d.wrapped)
	}
	before := d.raw[:at]
	if d.sanitized {
		before = text(before)
	}
	if d.marker != "" && len(before) >= len(d.marker) {
		before = d.marker + " " + before[len(d.marker):]
	}
	pos := 0
	for line := range strings.SplitSeq(d.wrapped, "\n") {
		if len(before) <= len(line) {
			return pos + len(before)
		}
		before = strings.TrimPrefix(before[len(line):], "\n")
		pos += len(line) + 1
	}
	return len(d.wrapped)
}

func (u *app) draftRows(maxLines int) (rows []string, x, y int) {
	w := u.screen.Width
	if u.searching {
		line := accent + bold + "⌕ " + reset + dim + "search: " + reset
		return []string{line + text(u.find.Text)}, ansi.StringWidth(line + text(u.find.Before())), 0
	}
	d := &u.draftLayout
	if d.width != w || d.raw != u.editor.Text {
		*d = wrapDraft(u.editor.Text, w)
	}
	if d.at != u.editor.At {
		d.at = u.editor.At
		d.cursor = d.cursorOffset(d.at)
	}
	wrapped := d.wrapped
	if d.raw == "" {
		placeholder := "Ask anything · / commands · @ files"
		if u.busy() {
			placeholder = "Write to the model; it reads this before its next step"
		}
		wrapped = ansi.Hardwrap(placeholder, w-2, true)
	}
	top := strings.LastIndexByte(wrapped[:d.cursor], '\n') + 1
	x = 2 + ansi.StringWidth(wrapped[top:d.cursor])
	if d.marker != "" && top == 0 {
		x -= 2
	}
	if x >= w {
		// A full final row has an implicit empty row after it.
		rest, _, _ := strings.Cut(wrapped[d.cursor:], "\n")
		top = d.cursor + len(rest) + 1
		x = 2
	}
	for top > 0 && y+1 < maxLines {
		top = strings.LastIndexByte(wrapped[:top-1], '\n') + 1
		y++
	}
	offset := top
	for line := range strings.SplitSeq(wrapped[min(top, len(wrapped)):], "\n") {
		prefix := "  "
		if len(rows) == 0 && top == 0 {
			prefix = accent + bold + "› " + reset
			if d.marker != "" {
				prefix = shellColor + bold + d.marker + " " + reset
				line = strings.TrimPrefix(line, d.marker+" ")
			}
		}
		if d.raw == "" {
			prefix += dim
		}
		rows = append(rows, prefix+d.refs.paint(line, offset))
		offset += len(line) + 1
		if len(rows) == maxLines {
			break
		}
	}
	if len(rows) == y {
		rows = append(rows, "  ")
	}
	return
}

func (u *app) trimProgress(rows []string, start, excess int, now time.Time) []string {
	primary, jobs, agents := &u.toolView, &u.jobView, &u.agentView
	removed := 0
	for _, d := range []*disclosure{jobs, agents, primary} {
		if d.row < 0 {
			continue
		}
		d.row -= removed
		n := min(d.height, excess-removed)
		if n == 0 {
			continue
		}
		d.height -= n
		first := start + d.row + 1
		if d == jobs && len(u.jobs) == 1 && d.height > 0 {
			first++ // keep the job description and the newest output
		} else if d != primary {
			first += d.height // keep the start of background lists
		}
		if d == primary && u.currentTool()["name"] == "parallel" && d.height > 0 {
			// Prefer active commands when only part of the batch fits.
			results := u.currentTool().Objects("progress")
			lines := rows[first : first+n+d.height]
			drop := n
			for i := len(lines) - 1; i >= 0 && drop > 0; i-- {
				if i < len(results) && results[i] != nil {
					lines = slices.Delete(lines, i, i+1)
					drop--
				}
			}
			copy(rows[first+n:], lines[drop:])
		}
		rows = slices.Delete(rows, first, first+n)
		removed += n
		if d == agents && d.height > 0 {
			rows[first-1] = u.agentSummary(d.height - 1)
		}
	}
	// The animated marks reflect visible details, not the requested height.
	if removed > 0 {
		tool, job, agent := u.activityLines(now)
		if jobs.row >= 0 {
			rows[start+jobs.row] = job
		}
		if agents.row >= 0 {
			rows[start+agents.row] = agent
		}
		if primary.row >= 0 {
			rows[start+primary.row] = tool
		}
	}
	// Drop the oldest queue previews before clipping any active headers.
	if removed < excess {
		n := min(excess-removed, len(u.turns)+len(u.queued))
		at := start + max(jobs.row+jobs.height, agents.row+agents.height, primary.row+primary.height) + 1
		rows = slices.Delete(rows, at, at+n)
	}
	return rows
}

func (u *app) bottom() (rows []string, x, y int) {
	u.activityRow, u.jobsRow = -1, -1
	u.toolView.row, u.jobView.row, u.agentView.row = -1, -1, -1
	u.placements = nil
	v := &u.reminderView
	v.row, v.width, v.height, v.overflow = -1, 0, 0, 0
	w, h := u.screen.Width, u.screen.Height
	if p := u.panel; p != nil {
		rows, x, y = p.Rows(w, h, accent, dim, band)
		if len(rows) < h {
			rows = append([]string{""}, rows...)
			if y >= 0 {
				y++
			}
		}
		return
	}
	hasReminder := len(u.s.State.Reminders) > 0 && !u.closing
	hasProgress := u.busy() || len(u.agents)+len(u.jobs)+len(u.turns) > 0
	if hasReminder || hasProgress {
		rows = append(rows, rule+" ┆")
	}
	if hasReminder {
		rows = append(rows, "") // filled after budgeting space for details
	}
	start := len(rows)
	now := time.Now()
	if hasProgress {
		rows = append(rows, u.progress(now)...)
	}
	color := rule
	if strings.HasPrefix(u.editor.Text, "!") {
		color = shellColor
	}
	line := color + strings.Repeat("─", w)
	rows = append(rows, "", line)
	at := len(rows)
	draft, x, y := u.draftRows(max(1, min(12, h-len(rows)-3)))
	y += len(rows)
	rows = append(rows, draft...)
	rows = append(rows, line)
	switch {
	case !u.searching && len(u.menu) > 0:
		rows = append(rows, u.menuRows(h-len(rows))...)
	case u.shortcuts:
		rows = append(rows, u.shortcutRows()...)
	default:
		rows = append(rows, u.footer())
	}
	// Keep room for the draft, activity and conversation even on short
	// screens. The thumbnails occupy blank rows, never part of a text row.
	var height int
	u.placements, height = u.draftImages(h-len(rows)+at, min(5, h/6, h-len(rows)-4))
	if height > 0 {
		rows = slices.Insert(rows, at, make([]string, height)...)
		y += height
	}
	// The connector may scroll off the top. Trim details before headers,
	// keeping the latest foreground output and all queued messages.
	if hasProgress && len(rows) > h+1 {
		before := len(rows)
		rows = u.trimProgress(rows, start, before-h-1, now)
		y -= before - len(rows)
	}
	// Reserve reminders first so they clip before active work. When visible,
	// move the slot past jobs and the entire visible agent group.
	if hasReminder && len(rows) <= h+1 {
		background := 0
		if u.jobView.row >= 0 {
			background = u.jobView.row + 1 + u.jobView.height
		}
		if u.agentView.row >= 0 {
			background = u.agentView.row + 1 + u.agentView.height
		}
		start--
		at := start + background
		copy(rows[start:at], rows[start+1:at+1])
		details := u.reminderDetails(min(h/3, h-len(rows)-1))
		rows = slices.Insert(rows, at+1, details...)
		y += len(details)
		v.height = len(details)
		rows[at] = u.reminderLine()
		v.row, v.width = h-len(rows)+at, ansi.StringWidth(rows[at])
		if u.toolView.row >= 0 {
			u.toolView.row += 1 + len(details)
		}
	}
	// Convert progress-relative offsets to screen coordinates.
	offset := h - len(rows) + start
	for _, d := range []*disclosure{&u.jobView, &u.agentView, &u.toolView} {
		if d.row >= 0 {
			d.row += offset
		}
	}
	u.jobsRow, u.activityRow = u.jobView.row, u.toolView.row
	if len(rows) > h {
		y -= len(rows) - h
		rows = rows[len(rows)-h:]
	}
	return
}

func (u *app) frame() ([]string, int, int) {
	if u.view != nil {
		return u.workerFrame()
	}
	w, h := u.screen.Width, u.screen.Height
	t := u.layout()
	body := t.rows
	bottom, x, y := u.bottom()
	n := max(0, h-len(bottom))
	if u.commandAnchor > 0 {
		// Keep the summary in sight even when expanding from the live bottom.
		top := max(u.selection.top, u.commandAnchor-1-max(0, n-4))
		u.scroll = len(body) - n - top
		u.commandAnchor = 0
	} else if (u.scroll > 0 || u.selection.dragging && u.bodyLines >= u.viewport) && u.bodyLines > 0 && !u.searching {
		u.scroll += len(body) - u.bodyLines
		// Keep the top of a scrolled conversation steady when a resize or
		// a growing draft takes rows away from a visible image strip.
		if len(t.strips) > 0 {
			u.scroll += u.viewport - n
		}
	}
	u.viewport, u.bodyLines = n, len(body)
	u.scroll = max(0, min(len(body)-n, u.scroll))
	end := len(body) - u.scroll
	start := max(0, end-n)
	rows := make([]string, h)
	copy(rows, body[start:end])
	if u.searching && u.find.Text != "" {
		for i := 0; i < end-start; i++ {
			rows[i] = u.highlight(rows[i], start+i)
		}
	}
	visible := end - start
	if u.scroll > 0 && n > 0 {
		visible--
		rows[n-1] = dim + fmt.Sprintf("  ↓ %d newer lines · scroll down, PgDn or End", u.scroll)
	}
	u.selection.paint(rows[:visible], t.runs, start, w)
	u.paintHover(rows[:visible], t, start)
	u.placeImages(t.strips, start, start+visible)
	copy(rows[n:], bottom)
	for i, row := range rows {
		rows[i] = ansi.Truncate(strings.ReplaceAll(row, "\n", " "), w, "…")
	}
	if y >= 0 {
		y += n
	}
	return rows, min(x, w-1), y
}

func (u *app) messageJump(down bool) {
	rows := u.conversation()
	top := max(0, len(rows)-u.scroll-u.viewport)
	step := -1
	if down {
		step = 1
	}
	for i := top + step; i >= 0 && i < len(rows); i += step {
		if strings.HasPrefix(rows[i], band+accent+bold+" › ") {
			u.scroll = max(0, len(rows)-u.viewport-i)
			return
		}
	}
	if down {
		u.scroll = 0
	}
}

type searchHit struct{ row, col int }

func positions(line, query string) []int {
	if query == "" {
		return nil
	}
	var cols []int
	s := strings.ToLower(ansi.Strip(line))
	offset := 0
	for {
		head, after, ok := strings.Cut(s, query)
		if !ok {
			return cols
		}
		offset += ansi.StringWidth(head)
		cols = append(cols, offset)
		offset += ansi.StringWidth(query)
		s = after
	}
}

func (u *app) jump(step int) {
	rows := u.conversation()
	u.moving = step != 0
	query := strings.ToLower(u.find.Text)
	var hits []searchHit
	for i, row := range rows {
		for _, col := range positions(row, query) {
			hits = append(hits, searchHit{i, col})
		}
	}
	here := u.hit
	if u.match == 0 {
		here = searchHit{len(rows), 0}
	}
	u.match, u.matches = 0, len(hits)
	if len(hits) == 0 {
		return
	}
	pick := len(hits) - 1
	if step > 0 {
		pick = 0
	}
	for i, hit := range hits {
		if hit == here && step == 0 {
			pick = i
			break
		}
		if hit.row < here.row || hit.row == here.row && hit.col < here.col {
			if step <= 0 {
				pick = i
			}
		} else if step > 0 && hit != here {
			pick = i
			break
		}
	}
	u.hit = hits[pick]
	u.match = pick + 1
	u.scroll = max(0, len(rows)-u.viewport-u.hit.row+max(0, u.viewport/2-1))
}

func (u *app) highlight(line string, row int) string {
	query := strings.ToLower(u.find.Text)
	cols := positions(line, query)
	if len(cols) == 0 {
		return line
	}
	var b strings.Builder
	last := 0
	for _, col := range cols {
		b.WriteString(ansi.Cut(line, last, col))
		style := band + warn + underline
		if u.hit == (searchHit{row, col}) {
			style = strings.Replace(accent, "[38;", "[48;", 1) + strings.Replace(band, "[48;", "[38;", 1) + bold + underline
		}
		last = col + ansi.StringWidth(query)
		b.WriteString(reset + style + ansi.Strip(ansi.Cut(line, col, last)) + reset)
	}
	b.WriteString(ansi.TruncateLeft(line, last, ""))
	return b.String()
}
