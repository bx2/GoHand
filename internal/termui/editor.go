package termui

import (
	"math/bits"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Editor uses byte offsets at grapheme boundaries, not screen columns. Long
// paste markers and attached images are edited as a single unit.
type Editor struct {
	Text         string
	At           int
	Vim, Normal  bool
	cut, last    string
	count        int
	undo         []draft
	redo         []draft
	historyBytes int
	dropped      bool
}
type draft struct {
	text string
	at   int
}

func (e *Editor) Before() string { return e.Text[:e.At] }
func (e *Editor) After() string  { return e.Text[e.At:] }
func (e *Editor) Set(s string) {
	e.dropped = true
	e.Text = s
	e.At = len(s)
	e.undo = nil
	e.redo = nil
	e.historyBytes = 0
	e.last = ""
	e.Normal = false
}

const maxHistoryBytes = 8 << 20

// A transfer can replace a small snapshot with a large one. Evict the
// farthest step first, favoring the new inverse on ties. If it can't fit
// even on its own, clear that direction so history never skips a step.
func (e *Editor) remember(to, from *[]draft) {
	*to = append(*to, draft{e.Text, e.At})
	e.historyBytes += len(e.Text)
	for len(*to) > 200 || e.historyBytes > maxHistoryBytes {
		stack := to
		if len(e.Text) <= maxHistoryBytes && len(*from) >= len(*to) {
			stack = from
		}
		old := (*stack)[0]
		e.historyBytes -= len(old.text)
		e.dropped = e.dropped || strings.Contains(old.text, "[")
		(*stack)[0] = draft{}
		*stack = (*stack)[1:]
	}
}

func (e *Editor) edit(start, end int, s string) {
	e.dropped = e.dropped || len(e.redo) != 0
	for _, d := range e.redo {
		e.historyBytes -= len(d.text)
	}
	e.redo = nil
	e.remember(&e.undo, &e.redo)
	text := e.Text[:start] + s + e.Text[end:]
	if s == "" && (start == 0 || end == len(e.Text)) {
		text = e.detach(text)
	}
	e.Text = text
	e.At = start + len(s)
}

// An edge deletion or cut can leave a tiny substring pinning the whole
// draft. Detach at powers of two rather than copying on every backspace.
func (e *Editor) detach(part string) string {
	if bits.Len(uint(len(part))) < bits.Len(uint(len(e.Text))) {
		return strings.Clone(part)
	}
	return part
}

func (e *Editor) cutRange(start, end int) {
	e.dropped = e.dropped || strings.Contains(e.cut, "[")
	e.cut = e.detach(e.Text[start:end])
	e.edit(start, end, "")
}

// Prepend keeps the cursor in place relative to the original draft.
func (e *Editor) Prepend(s string) {
	at := e.At
	e.edit(0, 0, s)
	e.At += at
}

func (e *Editor) Insert(s string)         { e.edit(e.At, e.At, s) }
func (e *Editor) Replace(n int, s string) { e.edit(e.At-n, e.At, s) }

var marker = regexp.MustCompile(`^\[(Pasted text #\d+ \+\d+ lines|Image #\d+)\]`)

func next(s string) int {
	if s == "" {
		return 0
	}
	if strings.HasPrefix(s, "[") {
		if m := marker.FindStringIndex(s); m != nil && m[0] == 0 {
			return m[1]
		}
	}
	g, _, _, _ := uniseg.FirstGraphemeClusterInString(s, -1)
	return len(g)
}

func previous(s string) int {
	if s == "" {
		return 0
	}
	if s[len(s)-1] == ']' {
		if i := strings.LastIndexByte(s, '['); i >= 0 && marker.MatchString(s[i:]) {
			return i
		}
	}
	if s[len(s)-1] < 128 {
		return len(s) - 1
	}
	i := strings.LastIndexByte(s, '\n') + 1
	for i < len(s) {
		j := i + next(s[i:])
		if j >= len(s) {
			return i
		}
		i = j
	}
	return 0
}

func (e *Editor) word(dir int) int {
	start := e.At
	if dir < 0 {
		// A backwards grapheme step may scan the entire line. Instead
		// find the last word start in a single forward pass. Skip whole
		// whitespace-only lines without scanning the rest of the draft.
		for start > 0 {
			line := strings.LastIndexByte(e.Text[:start], '\n') + 1
			word, blank := -1, true
			for i := line; i < start; {
				rest := e.Text[i:start]
				isSpace := space(rest)
				if blank && !isSpace {
					word = i
				}
				blank = isSpace
				i += next(rest)
			}
			if word >= 0 {
				return word
			}
			start = max(0, line-1)
		}
	} else {
		for start < len(e.Text) && !space(e.Text[start:]) {
			start += next(e.Text[start:])
		}
		for start < len(e.Text) && space(e.Text[start:]) {
			start += next(e.Text[start:])
		}
	}
	return start
}

func space(s string) bool { r, _ := utf8.DecodeRuneInString(s); return unicode.IsSpace(r) }
func (e *Editor) moveRow(dir int) bool {
	start := strings.LastIndexByte(e.Before(), '\n') + 1
	col := uniseg.StringWidth(e.Text[start:e.At])
	newStart := 0
	if dir < 0 {
		if start == 0 {
			return false
		}
		newStart = strings.LastIndexByte(e.Text[:start-1], '\n') + 1
	} else {
		n := strings.IndexByte(e.After(), '\n')
		if n < 0 {
			return false
		}
		newStart = e.At + n + 1
	}
	e.At = newStart
	width := 0
	for e.At < len(e.Text) && e.Text[e.At] != '\n' {
		step := next(e.After())
		width += uniseg.StringWidth(e.Text[e.At : e.At+step])
		if width > col {
			break
		}
		e.At += step
	}
	return true
}

func (e *Editor) history(from, to *[]draft) {
	if len(*from) == 0 {
		return
	}
	d := (*from)[len(*from)-1]
	*from = slices.Delete(*from, len(*from)-1, len(*from))
	e.historyBytes -= len(d.text)
	e.remember(to, from)
	e.Text, e.At = d.text, d.at
}

func (e *Editor) Key(k string) bool {
	if e.Vim && e.Normal && !strings.HasPrefix(k, Esc) {
		prev := e.last
		e.last = ""
		switch k {
		case "i":
			e.Normal = false
			return true
		case "a", "A", "I":
			e.Normal = false
			k = map[string]string{"a": Right, "A": "\x05", "I": "\x01"}[k]
		case "d", "c":
			if prev == k {
				e.cutRange(0, len(e.Text))
				if k == "c" {
					e.Normal = false
				}
			} else {
				e.last = k
			}
			return true
		case "w":
			if prev == "d" || prev == "c" {
				e.edit(e.At, e.word(1), "")
				e.Normal = prev != "c"
				return true
			}
			k = "\x1bf"
		case "h", "j", "k", "l", "x", "b", "0", "$", "u", "p", "D", "C", "G", "g":
			if k == "C" {
				e.Normal = false
			}
			k = map[string]string{"h": Left, "j": Down, "k": Up, "l": Right, "x": "\x04", "b": "\x1bb", "0": "\x01", "$": "\x05", "u": "\x1f", "p": "\x19", "D": "\x0b", "C": "\x0b", "G": "\x1b>", "g": "\x1b<"}[k]
		default:
			return true
		}
	}
	switch k {
	case Esc:
		if e.Vim && !e.Normal {
			e.Normal = true
			return true
		}
		return false
	case Left, "\x02":
		e.At = previous(e.Before())
	case Right, "\x06":
		e.At += next(e.After())
	case "\x1bb":
		e.At = e.word(-1)
	case "\x1bf":
		e.At = e.word(1)
	case "\x01":
		e.At = strings.LastIndexByte(e.Before(), '\n') + 1
	case "\x05", End:
		s, _, _ := strings.Cut(e.After(), "\n")
		e.At += len(s)
	case Lower:
		e.At = 0
	case Raise:
		e.At = len(e.Text)
	case Up, "\x10":
		return e.moveRow(-1)
	case Down, "\x0e":
		return e.moveRow(1)
	case "\x7f", "\x08":
		if e.At > 0 {
			e.edit(previous(e.Before()), e.At, "")
		}
	case "\x04", "\x1b[3~":
		if e.At < len(e.Text) {
			e.edit(e.At, e.At+next(e.After()), "")
		}
	case "\x0b":
		e.cutRange(e.At, len(e.Text))
	case "\x15":
		e.cutRange(0, e.At)
	case "\x17", "\x1b\x7f":
		e.cutRange(e.word(-1), e.At)
	case "\x19":
		e.Insert(e.cut)
	case "\x1f":
		e.history(&e.undo, &e.redo)
	case "\x1b_":
		e.history(&e.redo, &e.undo)
	case "\n":
		e.Insert("\n")
	default:
		if k == "" || k[0] < 32 {
			return false
		}
		e.Insert(k)
	}
	return true
}

// VisitRetained lets the caller release external data when the editor
// discards drafts. A cut can still be yanked after clearing the editor.
func (e *Editor) VisitRetained(visit func(string)) bool {
	if !e.dropped {
		return false
	}
	e.dropped = false
	visit(e.Text)
	e.VisitHistory(visit)
	return true
}

// VisitHistory includes text reachable by yank, undo or redo without
// consuming the eviction notification used by VisitRetained.
func (e *Editor) VisitHistory(visit func(string)) {
	visit(e.cut)
	for _, d := range e.undo {
		visit(d.text)
	}
	for _, d := range e.redo {
		visit(d.text)
	}
}
