package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Only the timeline can opt text into a selection. Coordinates are absolute
// transcript rows and terminal cells, never offsets into the painted screen.
// A row can have several runs (table cells), or none (controls and borders).
type textRun struct {
	row, col     int
	text, before string
	field        int // one-based table column, zero for ordinary text
}

type textRuns []textRun

func (r textRuns) from(row int) int {
	return sort.Search(len(r), func(i int) bool { return r[i].row >= row })
}

func (r textRuns) between(first, end int) textRuns {
	return r[r.from(first):r.from(end)]
}

func (r *textRuns) appendAt(other textRuns, row, col int) {
	for _, run := range other {
		run.row += row
		run.col += col
		*r = append(*r, run)
	}
}

// Recover the spaces the wrapper consumed, distinguishing a break at a
// space from one in the middle of a path. Call once per logical line.
func (r *textRuns) wrapped(row, col int, source string, lines []string) {
	remaining := ansi.Strip(source)
	for i, line := range lines {
		part := strings.TrimRight(ansi.Strip(line), " ")
		before := "\n"
		if i > 0 {
			rest := strings.TrimLeft(remaining, " ")
			before = remaining[:len(remaining)-len(rest)]
			remaining = rest
		}
		*r = append(*r, textRun{row: row + i, col: col, text: part, before: before})
		remaining = strings.TrimPrefix(remaining, part)
	}
}

type cell struct{ row, col int }

type selection struct {
	runs            textRuns
	top, end, width int // visible transcript, excluding the scrollback hint
	start, tip      cell
	last            cell
	pressed         time.Time
	dragging        bool
	edge            int
	nextScroll      time.Time
	image           *previewImage
	command         commandNode
}

func (s *selection) clear() {
	*s = selection{runs: s.runs, top: s.top, end: s.end, width: s.width}
}

func (s *selection) bounds() (a, b cell, ok bool) {
	a, b = s.start, s.tip
	if a.row > b.row || a.row == b.row && a.col > b.col {
		a, b = b, a
	}
	return a, b, a != b
}

func (s *selection) press(x, y int, now time.Time) {
	at := cell{s.top + y, x}
	s.clear()
	if y < 0 || at.row >= s.end {
		return
	}
	line := s.runs.between(at.row, at.row+1)
	if len(line) == 0 {
		return
	}
	s.start, s.tip, s.last, s.pressed, s.dragging = at, at, at, now, true
}

func (s *selection) move(x, y int, now time.Time) {
	if !s.dragging || s.end <= s.top {
		return
	}
	row := s.top + y
	edge := 0
	switch {
	case row <= s.top:
		edge = -1
	case row >= s.end-1:
		edge = 1
	}
	if edge != s.edge {
		s.nextScroll = now.Add(90 * time.Millisecond)
	}
	s.edge = edge
	// Beyond the transcript, extend only to the last displayed character.
	if row >= s.end {
		x = s.width - 1
	}
	if row < s.top {
		x = 0
	}
	s.tip = cell{max(s.top, min(row, s.end-1)), x}
}

func (u *app) scrollSelection(now time.Time) bool {
	s := &u.selection
	if s.edge == 0 || !s.dragging || now.Before(s.nextScroll) {
		return false
	}
	scroll := max(0, min(u.scroll-s.edge, u.bodyLines-u.viewport))
	if scroll == u.scroll {
		return false
	}
	u.scroll = scroll
	s.nextScroll = now.Add(65 * time.Millisecond)
	return true
}

// A wide glyph is one selectable unit, even if the pointer lands on its
// second cell. Use the same clipping for painting and copying.
func (r textRun) clip(a, b cell) (int, string) {
	lo, hi := 0, ansi.StringWidth(r.text)
	if r.row == a.row {
		lo = max(0, a.col-r.col)
	}
	if r.row == b.row {
		hi = min(hi, b.col+1-r.col)
	}
	if lo >= hi {
		return 0, ""
	}
	if lo == 0 && hi == ansi.StringWidth(r.text) {
		return r.col, r.text
	}
	col := 0
	for rest := r.text; rest != "" && col < hi; {
		g, w := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		if col < lo && col+w > lo {
			lo = col
		}
		if col+w > hi {
			hi = col + w
		}
		col += w
		rest = rest[len(g):]
	}
	return r.col + lo, ansi.Cut(r.text, lo, hi)
}

func (s *selection) selected() string {
	a, b, ok := s.bounds()
	if !ok {
		return ""
	}
	var out strings.Builder
	// A table's physical lines interleave fragments from several cells.
	// Collect them by column, then emit each logical row just once.
	var fields []string
	flush := func() {
		if len(fields) == 0 {
			return
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(strings.Trim(strings.Join(fields, "\t"), "\t"))
		fields = nil
	}
	for _, r := range s.runs.between(a.row, b.row+1) {
		if r.field == 0 || r.before == "\n" {
			flush()
		}
		_, part := r.clip(a, b)
		if part == "" && r.text != "" {
			continue
		}
		if r.field > 0 {
			for len(fields) < r.field {
				fields = append(fields, "")
			}
			f := &fields[r.field-1]
			if *f != "" {
				*f += r.before
			}
			*f += part
			continue
		}
		if out.Len() > 0 {
			out.WriteString(r.before)
		}
		out.WriteString(part)
	}
	flush()
	return strings.Trim(out.String(), "\n")
}

// Only changes inside the selection should cancel it. A streaming reply
// can keep growing on the same row after the last selected cell.
func (s *selection) unchanged(runs textRuns, a, b cell) bool {
	return slices.EqualFunc(s.runs.between(a.row, b.row+1), runs.between(a.row, b.row+1), func(old, now textRun) bool {
		if old == now {
			return true
		}
		x, first := old.clip(a, b)
		y, second := now.clip(a, b)
		return old.row == now.row && old.field == now.field && old.before == now.before && x == y && first == second
	})
}

const reverse = "\x1b[7m"
const reverseOff = "\x1b[27m"

func (s *selection) paint(rows []string, runs textRuns, top, width int) {
	// Resizing, folding or replacing selected text invalidates its coordinates.
	a, b, ok := s.bounds()
	if s.width != width || (ok || s.dragging) && !s.unchanged(runs, a, b) {
		s.clear()
	}
	s.runs, s.top, s.end, s.width = runs, top, top+len(rows), width
	if len(rows) == 0 {
		s.clear()
		return
	}
	if s.dragging && s.edge != 0 {
		s.tip.row = s.top
		if s.edge > 0 {
			s.tip.row = s.end - 1
		}
	}
	a, b, ok = s.bounds()
	if !ok || b.row < top || a.row >= s.end {
		return
	}
	for row := max(top, a.row); row < min(s.end, b.row+1); row++ {
		i := row - top
		rows[i] = selectionLine(rows[i], runs.between(row, row+1), a, b)
	}
}

// Apply reverse video in one pass over the original row. Repeatedly slicing
// an already highlighted row would duplicate ANSI codes for every cell.
func selectionLine(line string, runs textRuns, a, b cell) string {
	var out strings.Builder
	col := 0
	for _, r := range runs {
		start, part := r.clip(a, b)
		if part == "" {
			continue
		}
		end := start + ansi.StringWidth(part)
		active := false
		for col < end && len(line) > 0 {
			if line[0] == '\x1b' {
				seq, _, n, _ := ansi.DecodeSequence(line, 0, nil)
				line = line[n:]
				out.WriteString(seq)
				if seq == reset || seq == ansi.ResetStyle {
					active = false
				}
				continue
			}
			// DecodeSequence treats printable ASCII as one byte, even when
			// it is the base of a longer grapheme such as e + acute accent.
			glyph, w := ansi.FirstGraphemeCluster(line, ansi.GraphemeWidth)
			line = line[len(glyph):]
			if col >= start && !active {
				out.WriteString(reverse)
				active = true
			}
			out.WriteString(glyph)
			col += w
		}
		if active {
			out.WriteString(reverseOff)
		}
	}
	if out.Len() == 0 {
		return line
	}
	out.WriteString(line)
	return out.String()
}

func (u *app) commandAt(x, y int) commandNode {
	s := &u.selection
	row := s.top + y
	t := &u.layoutCache.frame
	node, ok := t.commandRows[row]
	left := 3 // circle after the main branch
	if node.child > 0 {
		left += 2
	}
	if !ok || u.searching || row >= s.end || x < left || x >= ansi.StringWidth(t.rows[row]) {
		return commandNode{}
	}
	return node
}

func (u *app) mouse(k string) {
	if !u.screen.Mouse || u.panel != nil {
		return
	}
	var code, x, y int
	if _, err := fmt.Sscanf(k, "\x1b[<%d;%d;%d", &code, &x, &y); err != nil || x < 1 || y < 1 {
		return
	}
	if code&32 == 0 { // Pointer motion is not an acknowledgement.
		u.outcome = ""
	}
	x--
	y--
	s := &u.selection
	if code == 35 {
		if !u.blurred {
			u.hover = u.paragraphAt(x, y)
		}
		return
	}
	u.hover = nil
	command := s.command
	s.command = commandNode{}
	pressed := s.image
	s.image = nil
	v := &u.reminderView
	var header *disclosure
	var down cell
	for _, d := range []*disclosure{&u.jobView, &u.agentView, &v.disclosure, &u.toolView} {
		if code == 0 && y == d.row && x >= 1 && x < d.width {
			header, down = d, d.pressed
		}
		d.pressed = cell{}
	}
	if (code == 64 || code == 65) && v.overflow > 0 && y >= v.row && y <= v.row+v.height {
		step := min(3, v.height)
		if code == 64 {
			step = -step
		}
		v.offset = max(0, min(v.overflow, v.offset+step))
		return
	}
	if header != nil {
		at := cell{y + 1, x + 1}
		if strings.HasSuffix(k, "M") {
			s.clear()
			header.pressed = at
			return
		}
		if down == at && strings.HasSuffix(k, "m") {
			header.toggled = !header.toggled
			if header == &v.disclosure {
				v.offset = 0
			}
			return
		}
	}
	now := time.Now()
	switch code {
	case 64:
		u.scroll += 3
	case 65:
		u.scroll -= 3
	case 32:
		s.move(x, y, now) // left button held
	case 0:
		if strings.HasSuffix(k, "M") {
			if p := u.paragraphAt(x, y); p != nil && !s.dragging && s.start == s.tip && s.last == (cell{s.top + y, x}) && now.Sub(s.pressed) < 400*time.Millisecond {
				s.clear()
				if strings.HasPrefix(u.editor.Text, "!") || strings.HasPrefix(u.editor.Text, "/") {
					u.show("Clear the command before quoting a paragraph")
					return
				}
				if p.ref != "" {
					ref := "@" + p.ref
					// Never break the literal quote prefix: doing so could activate
					// a quoted image path or paste marker on submission.
					before := u.editor.Before()
					line := strings.LastIndexByte(before, '\n') + 1
					if strings.HasPrefix(u.editor.Text[line:], "> ") {
						switch u.editor.At - line {
						case 0:
							ref += "\n"
						case 1:
							ref = " " + ref
						}
					}
					if before != "" && !strings.ContainsAny(before[len(before)-1:], " \t\n") && !strings.HasPrefix(ref, " ") {
						ref = " " + ref
					}
					after := u.editor.Text[u.editor.At:]
					reuseSpace := after != "" && strings.ContainsAny(after[:1], " \t")
					if !strings.HasSuffix(ref, "\n") && !reuseSpace {
						ref += " "
					}
					if !u.safeTopicEdit(0, ref) {
						return
					}
					u.editor.Insert(ref)
					if reuseSpace {
						u.editor.At++
					}
					u.menu = nil
					return
				} else {
					u.editor.Prepend("> " + strings.ReplaceAll(p.text, "\n", "\n> ") + "\n\n")
				}
				u.refreshMenu()
				return
			}
			s.press(x, y, now)
			if id := u.commandAt(x, y); id.call != 0 {
				s.last, s.command = cell{y, x}, id
			} else if image := u.imageAt(x, y); image != nil {
				s.last, s.image = cell{y, x}, image
			}
			return
		}
		if command.call != 0 && strings.HasSuffix(k, "m") && s.last == (cell{y, x}) && u.commandAt(x, y) == command {
			s.clear()
			if u.commandToggles == nil {
				u.commandToggles = make(map[commandNode]bool)
			}
			// A group key preserves its boundary even after returning to the
			// Ctrl+O default. Only its value controls the expansion override.
			u.commandToggles[command] = !u.commandToggles[command]
			if u.expanded == u.commandToggles[command] {
				// Rebuild only the outputs still visible after folding.
				u.outputs = outputCache{}
			}
			u.commandAnchor = s.top + y + 1
			u.layoutCache = layoutCache{}
			return
		}
		if pressed != nil && strings.HasSuffix(k, "m") && s.last == (cell{y, x}) && u.imageAt(x, y) == pressed {
			u.openImage(pressed.url)
			return
		}
		if !s.dragging {
			return
		}
		s.move(x, y, now)
		s.dragging, s.edge = false, 0
		if value := s.selected(); strings.TrimSpace(value) != "" {
			u.copyText(value)
		}
	}
}
