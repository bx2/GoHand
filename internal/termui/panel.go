package termui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type Choice struct{ Label, Hint string }
type Panel struct {
	Checked                                                 []bool
	EditChoice                                              func(int)
	choiceOffset, choicePage, choiceLimit                   int
	WrapInput                                               bool
	inputWidth                                              int
	Title, Subtitle                                         string
	Choices                                                 []Choice
	Filter, AllowNew, Prompt, Secret, Effort, Speed, Window bool
	Index                                                   int
	Input                                                   Editor
	Complete                                                func(index int, text string)
}

func (p *Panel) filtered() []int {
	var found []int
	exact := false
	for i, c := range p.Choices {
		if c.Label == p.Input.Text {
			exact = true
		}
		if !p.Filter || strings.Contains(strings.ToLower(c.Label+" "+c.Hint), strings.ToLower(p.Input.Text)) {
			found = append(found, i)
		}
	}
	if p.AllowNew && !exact && p.Input.Text != "" {
		found = append(found, len(p.Choices))
	}
	return found
}

func (p *Panel) Key(key string) bool {
	if p.Checked != nil {
		switch key {
		case " ":
			p.Checked[p.Index] = !p.Checked[p.Index]
			return false
		case "e":
			if p.EditChoice != nil {
				p.EditChoice(p.Index)
			}
			return false
		case PgUp:
			p.choiceOffset = max(0, p.choiceOffset-p.choicePage)
			return false
		case PgDn:
			p.choiceOffset = min(p.choiceLimit, p.choiceOffset+p.choicePage)
			return false
		case Up, Down, "\x10", "\x0e", "\t":
			p.choiceOffset = 0
		}
	}
	if p.WrapInput && p.inputWidth > 0 && (key == Up || key == Down) {
		lines, row, col := p.wrappedInput()
		if key == Up {
			row--
		} else {
			row++
		}
		if row >= 0 && row < len(lines) {
			p.Input.At = lines[row].start + len(ansi.Truncate(lines[row].text, col, ""))
			if row+1 < len(lines) && p.Input.At == lines[row+1].start {
				p.Input.At = previous(p.Input.Before())
			}
		}
		return false
	}
	list := p.filtered()
	count := len(list)
	at := -1
	if count > 0 {
		p.Index = max(0, min(p.Index, count-1))
		at = list[p.Index]
	}
	switch key {
	case Esc, "\x03", "\x04":
		p.Complete(-1, "")
		return true
	case Enter:
		if p.Prompt {
			p.Complete(0, p.Input.Text)
			return true
		}
		if at < 0 {
			return false
		}
		if at == len(p.Choices) {
			p.Complete(at, p.Input.Text)
		} else {
			p.Complete(at, p.Choices[at].Label)
		}
		return true
	case Up, "\x10", Lower, Slower, Smaller:
		if (key != Lower || p.Effort) && (key != Slower || p.Speed) && (key != Smaller || p.Window) {
			p.Index = max(0, p.Index-1)
		}
	case Down, "\x0e", Raise, Faster, Larger, "\t":
		if (key != Raise || p.Effort) && (key != Faster || p.Speed) && (key != Larger || p.Window) {
			p.Index = min(count-1, p.Index+1)
		}
	case PgUp:
		p.Index = max(0, p.Index-6)
	case PgDn:
		p.Index = min(count-1, p.Index+6)
	default:
		if p.Filter || p.Prompt {
			if data, ok := strings.CutPrefix(key, Paste); ok {
				p.Input.Insert(strings.TrimSpace(data))
			} else {
				p.Input.Key(key)
			}
			p.Index = 0
		}
	}
	return false
}

func (p *Panel) Rows(w, h int, accent, dim, band string) (rows []string, x, y int) {
	const reset = "\x1b[0m"
	y = -1
	rows = append(rows, "\x1b[1m "+ansi.Truncate(ansi.Strip(p.Title), w-2, "…")+reset)
	if p.Subtitle != "" {
		for _, line := range strings.Split(ansi.Wrap(ansi.Strip(p.Subtitle), w-2, ""), "\n") {
			if len(rows) >= h-4 {
				break
			}
			rows = append(rows, " "+dim+line)
		}
	}
	rows = append(rows, "")
	if p.Checked != nil {
		return p.wrappedChoices(rows, w, h, accent, dim, band), 0, -1
	}
	if p.WrapInput && p.Prompt && !p.Secret {
		p.inputWidth = max(1, w-3)
		lines, row, col := p.wrappedInput()
		room := max(1, h-len(rows)-2)
		top := max(0, min(row-room/2, len(lines)-room))
		x, y = 3+col, len(rows)+row-top
		for i := top; i < min(len(lines), top+room); i++ {
			prefix := "   "
			if i == 0 {
				prefix = accent + " › " + reset
			}
			rows = append(rows, prefix+lines[i].text)
		}
	} else if p.Filter || p.Prompt {
		value, before := p.Input.Text, p.Input.Before()
		if p.Secret {
			value = strings.Repeat("•", len([]rune(value)))
			before = strings.Repeat("•", len([]rune(before)))
		}
		if value == "" && p.Filter {
			value = dim + "type to filter"
		}
		y = len(rows)
		x = 3 + ansi.StringWidth(before)
		rows = append(rows, accent+" › "+reset+value)
	}
	list := p.filtered()
	p.Index = max(0, min(p.Index, len(list)-1))
	n := max(1, min(10, h-len(rows)-2))
	if len(list) > n {
		n = max(1, n-1)
	}
	start := max(0, min(p.Index-n/2, len(list)-n))
	end := min(len(list), start+n)
	get := func(i int) Choice {
		if list[i] >= len(p.Choices) {
			return Choice{Label: "Use “" + p.Input.Text + "”"}
		}
		row := p.Choices[list[i]]
		return Choice{ansi.Strip(row.Label), ansi.Strip(row.Hint)}
	}
	label, detail := 0, 0
	for i := range list {
		c := get(i)
		label = max(label, ansi.StringWidth(c.Label))
		detail = max(detail, ansi.StringWidth(c.Hint))
	}
	room := max(1, w-4)
	stack := detail > 0 && len(list) <= 6 && (label+2+detail > room || label > 36) && len(rows)+len(list)*2+2 <= h
	if !stack && detail > 0 {
		label = min(label, max(room-14, 10))
	}
	label = min(label, room)
	for i := start; i < end; i++ {
		c := get(i)
		pre, desc, fill := "   ", dim, ""
		if i == p.Index {
			pre = band + accent + " ❯ \x1b[1m"
			desc = reset + band + accent
			fill = band
		}
		add := func(line string) {
			if i == p.Index {
				line += reset + fill + strings.Repeat(" ", max(0, w-ansi.StringWidth(line)))
			}
			rows = append(rows, line+reset)
		}
		val := ansi.Truncate(c.Label, label, "…")
		line := pre + val
		if !stack && detail > 0 {
			box := max(0, min(detail, room-label-2))
			hint := ansi.Truncate(c.Hint, box, "…")
			line += strings.Repeat(" ", label-ansi.StringWidth(val)) + desc + "  " + hint + strings.Repeat(" ", box-ansi.StringWidth(hint))
		}
		add(line)
		if stack && c.Hint != "" {
			add(desc + "     " + ansi.Truncate(c.Hint, max(1, room-2), "…"))
		}
	}
	if len(list) == 0 && !p.Prompt {
		rows = append(rows, dim+"   nothing matches")
	}
	if len(list) > n {
		rows = append(rows, fmt.Sprintf("   %s%d of %d", dim, p.Index+1, len(list)))
	}
	help := "↑↓ move · enter select · esc cancel"
	if p.Effort {
		help += " · alt+< lower · alt+> raise"
	}
	if p.Window {
		help += " · alt+- smaller · alt+= larger"
	}
	if p.Speed {
		help += " · alt+; slower · alt+' faster"
	}
	if p.Prompt {
		help = "esc cancel · enter confirm"
	}
	if len(rows)+2 <= h {
		rows = append(rows, "")
	}
	rows = append(rows, dim+" "+ansi.Truncate(help, w-2, "…"))
	if len(rows) > h {
		rows = rows[:h]
	}
	return
}

// Soft wraps are display-only. Byte offsets put the cursor back in the
// original text when moving between terminal rows.
type inputLine struct {
	start int
	text  string
}

func (p *Panel) wrappedInput() ([]inputLine, int, int) {
	var lines []inputLine
	offset, row := 0, 0
	for source := range strings.SplitSeq(p.Input.Text, "\n") {
		for part := range strings.SplitSeq(ansi.Hardwrap(source, p.inputWidth, true), "\n") {
			lines = append(lines, inputLine{offset, part})
			offset += len(part)
		}
		if ansi.StringWidth(lines[len(lines)-1].text) == p.inputWidth && offset == len(p.Input.Text) {
			lines = append(lines, inputLine{offset, ""})
		}
		offset++
	}
	for row+1 < len(lines) && lines[row+1].start <= p.Input.At {
		row++
	}
	return lines, row, ansi.StringWidth(p.Input.Text[lines[row].start:p.Input.At])
}

// Page by physical lines within a long choice, but keep arrow navigation
// and Enter tied to the logical choice, regardless of terminal width.
func (p *Panel) wrappedChoices(rows []string, w, h int, accent, dim, band string) []string {
	const reset = "\x1b[0m"
	var lines []string
	first, end := 0, 0
	for i, c := range p.Choices {
		selected := i == p.Index
		if selected {
			first = len(lines)
		}
		add := func(value string, indent int, style string) {
			for line := range strings.SplitSeq(ansi.Wrap(ansi.Strip(value), max(1, w-indent-1), ""), "\n") {
				prefix := strings.Repeat(" ", indent)
				if selected {
					if len(lines) == first {
						prefix = " ❯ "
					}
					prefix = band + accent + prefix
					line += strings.Repeat(" ", max(0, w-indent-ansi.StringWidth(line)))
				} else if indent == 5 {
					prefix = dim + prefix
				}
				lines = append(lines, prefix+style+line+reset)
			}
		}
		style := ""
		if selected {
			style = "\x1b[1m"
		}
		mark := "[ ] "
		if p.Checked[i] {
			mark = "[x] "
		}
		add(mark+c.Label, 3, style)
		if c.Hint != "" {
			add(c.Hint, 5, "")
		}
		if selected {
			end = len(lines)
		}
	}
	room := max(1, h-len(rows)-2)
	p.choicePage = room
	p.choiceLimit = max(0, end-first-room)
	p.choiceOffset = min(p.choiceOffset, p.choiceLimit)
	top := max(0, min(first+p.choiceOffset-max(0, (room-(end-first))/2), len(lines)-room))
	rows = append(rows, lines[top:min(len(lines), top+room)]...)
	help := "Space toggle · Enter apply · e edit · Esc cancel"
	if p.choiceLimit > 0 {
		help = "PgUp/PgDn scroll · " + help
	}
	if len(lines) > room {
		rows = append(rows, fmt.Sprintf("   %s%d of %d", dim, p.Index+1, len(p.Choices)))
	}
	return append(rows, dim+" "+ansi.Truncate(help, max(1, w-2), ""))
}
