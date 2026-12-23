package cli

import (
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type paragraph struct {
	first, end       int
	reply, index     int
	focus, replyTime string
}

// Use the same rendered text as drag-copy, including spaces lost to soft
// wrapping. Keep coordinates in the cached timeline, not screen space.
func (t *timeline) indexParagraphs(reply renderedReply, number int, stamp string) {
	offset := len(t.rows) - len(reply.rows)
	n, first := 0, 0
	// A soft wrap can render as an empty row (notably in indented code).
	// Only logical breaks divide paragraphs or advance their numbers.
	for i := 0; first < len(reply.rows); i++ {
		end := len(reply.rows)
		if i < len(reply.breaks) {
			end = min(end, reply.breaks[i])
		}
		start := first
		first = end + 1
		runs := reply.runs.between(start, end)
		if len(runs) == 0 || runs[0].field != 0 {
			continue
		}
		var b strings.Builder
		for i, r := range runs {
			if i > 0 {
				b.WriteString(r.before)
			}
			b.WriteString(r.text)
		}
		text := strings.TrimSpace(b.String())
		if text == "" {
			continue
		}

		n++
		t.paragraphs = append(t.paragraphs, paragraph{offset + start, offset + end, number, n, text, stamp})
	}
}

func (u *app) paragraphAt(x, y int) *paragraph {
	s := &u.selection
	row := s.top + y
	if u.s.ID == "" || u.busy() || u.searching || y < 0 || row >= s.end || x < 0 || x >= s.width {
		return nil
	}
	return u.layoutCache.frame.paragraphAtRow(row)
}

func (t *timeline) paragraphAtRow(row int) *paragraph {
	paragraphs := t.paragraphs
	i := sort.Search(len(paragraphs), func(i int) bool { return paragraphs[i].end > row })
	if i == len(paragraphs) || paragraphs[i].first > row {
		return nil
	}
	return &paragraphs[i]
}

func (u *app) paintHover(rows []string, t timeline, top int) {
	p := u.hover
	if p == nil || u.panel != nil || u.searching || u.selection.dragging || u.busy() {
		return
	}
	if t.paragraphAtRow(p.first) != p {
		return
	}
	// Markdown and the timeline use different spellings of SGR reset.
	restore := strings.NewReplacer(reset, reset+band, ansi.ResetStyle, ansi.ResetStyle+band)
	for j := max(p.first, top); j < min(p.end, top+len(rows)); j++ {
		line := rows[j-top]
		padding := strings.Repeat(" ", max(0, t.width-ansi.StringWidth(line)))
		rows[j-top] = band + restore.Replace(line) + padding + reset
	}
}
