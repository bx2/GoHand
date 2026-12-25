package termui

import (
	"fmt"
	"maps"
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
	Text        string
	At          int
	Vim, Normal bool
	cut, last   string
	count       int
	undo        []draft
	redo        []draft
	dropped     bool
	// A marker is live only in the draft where it was inserted. Share the
	// maps with undo snapshots until a binding changes, not on every key.
	Images, Pastes       map[string]string
	LastImage, lastPaste int
	Revision             uint64 // identifies edits that can change the meaning of identical text
}
type draft struct {
	text           string
	at             int
	images, pastes map[string]string
}

func (e *Editor) snapshot() draft { return draft{e.Text, e.At, e.Images, e.Pastes} }

// A binding may be allocated just before inserting a marker. Filter on
// restore as well as deletion so undoing that insert restores plain text.
func visibleBindings(s string, bindings map[string]string) map[string]string {
	for key := range bindings {
		if !strings.Contains(s, key) {
			bindings = maps.Clone(bindings)
			maps.DeleteFunc(bindings, func(k, _ string) bool { return !strings.Contains(s, k) })
			break
		}
	}
	return bindings
}

func (e *Editor) PruneBindings() {
	e.Images = visibleBindings(e.Text, e.Images)
	e.Pastes = visibleBindings(e.Text, e.Pastes)
}

// Reserve literal examples in the draft and in any clipboard text being
// inserted. Keep numbering monotonic across history and parked drafts.
func (e *Editor) BindImage(url, reserved string) string {
	return e.bind(&e.Images, &e.LastImage, "[Image #%d]", url, reserved)
}

func (e *Editor) BindPaste(body, reserved string) string {
	format := fmt.Sprintf("[Pasted text #%%d +%d lines]", strings.Count(body, "\n")+1)
	return e.bind(&e.Pastes, &e.lastPaste, format, body, reserved)
}

func (e *Editor) bind(bindings *map[string]string, id *int, format, value, reserved string) string {
	for {
		*id++
		key := fmt.Sprintf(format, *id)
		if strings.Contains(reserved, key) || e.Retains(key) {
			continue
		}
		next := make(map[string]string, len(*bindings)+1)
		maps.Copy(next, *bindings)
		next[key] = value
		*bindings = next
		return key
	}
}

func (e *Editor) Before() string { return e.Text[:e.At] }
func (e *Editor) After() string  { return e.Text[e.At:] }
func (e *Editor) Set(s string) {
	e.Revision++
	e.dropped = true
	e.Text = s
	e.At = len(s)
	e.undo = nil
	e.redo = nil
	e.last = ""
	e.Normal = false
}

func (e *Editor) edit(start, end int, s string) {
	e.Revision++
	e.undo = append(e.undo, e.snapshot())
	if len(e.undo) > 200 {
		e.dropped = e.dropped || strings.Contains(e.undo[0].text, "[")
		e.undo[0] = draft{}
		e.undo = e.undo[1:]
	}
	e.dropped = e.dropped || len(e.redo) != 0
	e.redo = nil
	left, right := e.Text[:start], e.Text[end:]
	// Prepending a quote leaves the cursor in the untouched suffix. Count
	// any bytes gained by renumbering markers before that cursor only.
	offset := max(0, e.At-end)
	next := left + s + right
	// Only occurrences outside the edited range retain their attachment.
	// If this edit also creates an identical literal (even across a join),
	// renumber the surviving attachments, never the newly typed text.
	rebind := func(bindings *map[string]string, bind func(string, string) string) {
		for key, value := range *bindings {
			// Search only the insertion and markers straddling its edges.
			start := max(0, len(left)-len(key)+1)
			end := min(len(next), len(left)+len(s)+len(key)-1)
			if !strings.Contains(next[start:end], key) || !strings.Contains(e.Text, key) {
				continue
			}
			replacement := bind(value, next)
			left = strings.ReplaceAll(left, key, replacement)
			offset += strings.Count(right[:offset], key) * (len(replacement) - len(key))
			right = strings.ReplaceAll(right, key, replacement)
			next = left + s + right
			delete(*bindings, key) // bind has already cloned this map
		}
	}
	rebind(&e.Images, e.BindImage)
	rebind(&e.Pastes, e.BindPaste)
	e.Text, e.At = next, len(left)+len(s)+offset
	if end > start {
		e.PruneBindings()
	}
}

// Prepend keeps the cursor in place relative to the original draft.
func (e *Editor) Prepend(s string) { e.edit(0, 0, s) }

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
	e.Revision++
	*to = append(*to, e.snapshot())
	d := (*from)[len(*from)-1]
	*from = slices.Delete(*from, len(*from)-1, len(*from))
	e.Text, e.At = d.text, d.at
	e.Images, e.Pastes = d.images, d.pastes
	e.PruneBindings()
}

// Clipboard lets the prompt editor keep attachment data with cut text.
// Plain text fields use the editor's own string buffer instead.
type Clipboard interface {
	Cut(string)
	Yank() string
}

func (e *Editor) Key(k string) bool { return e.KeyWithClipboard(k, nil) }

func (e *Editor) KeyWithClipboard(k string, clipboard Clipboard) bool {
	cut := func(s string) {
		if clipboard != nil {
			clipboard.Cut(s)
		} else {
			e.cut = s
		}
	}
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
				cut(e.Text)
				e.edit(0, len(e.Text), "")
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
		cut(e.After())
		e.edit(e.At, len(e.Text), "")
	case "\x15":
		cut(e.Before())
		e.edit(0, e.At, "")
	case "\x17", "\x1b\x7f":
		start := e.word(-1)
		cut(e.Text[start:e.At])
		e.edit(start, e.At, "")
	case "\x19":
		if clipboard == nil {
			e.Insert(e.cut)
		} else {
			e.Insert(clipboard.Yank())
		}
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

// Retains reports whether a string can reappear through undo or redo.
// A new attachment marker must not give an old literal a new meaning.
func (e *Editor) Retains(s string) bool {
	contains := func(d draft) bool { return strings.Contains(d.text, s) }
	return strings.Contains(e.Text, s) || slices.ContainsFunc(e.undo, contains) || slices.ContainsFunc(e.redo, contains)
}

// VisitRetained lets the caller release external data when the editor
// discards drafts. A cut can still be yanked after clearing the editor.
func (e *Editor) VisitRetained(visit func(string)) bool {
	if !e.dropped {
		return false
	}
	e.dropped = false
	visit(e.Text)
	visit(e.cut)
	for _, d := range e.undo {
		visit(d.text)
	}
	for _, d := range e.redo {
		visit(d.text)
	}
	return true
}
