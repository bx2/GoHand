package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
)

// Keep one readable conversation. Slide the window over deep trees so
// focusing either edge reveals the next column.
const foldWidth = 4

type paneGeometry struct {
	left, top, width, height int
	first, end               int
}

func (u *app) pane() paneGeometry {
	w, h := u.screen.Width, u.screen.Height
	g := paneGeometry{width: w, height: h}
	n := len(u.tree) - 1
	if n <= 0 {
		return g
	}
	if h >= 10 {
		g.top, g.height = 1, h-1
	}
	count := min(n, (w-10)/foldWidth, max(2, w/12))
	if count <= 0 {
		return g
	}
	g.first = max(0, min(u.active-(count+1)/2, n-count))
	g.end = g.first + count + 1
	g.left = (u.active - g.first) * foldWidth
	g.width -= count * foldWidth
	return g
}

// Only a real topic creates a dot. Group children by parent in reading
// order, without opening any of the folded transcripts.
func topicChildren(tree []session.TopicNode) [][]int {
	children := make([][]int, len(tree))
	for i, node := range tree {
		if node.Parent >= 0 {
			children[node.Parent] = append(children[node.Parent], i)
		}
	}
	for _, list := range children {
		slices.SortFunc(list, func(i, j int) int {
			a, b := tree[i].Link, tree[j].Link
			return cmp.Or(cmp.Compare(a.Reply, b.Reply), cmp.Compare(a.Paragraph, b.Paragraph))
		})
	}
	return children
}

func (u *app) columnTitle(i int) string {
	if i == 0 {
		return "Root"
	}
	return strings.Join(strings.Fields(text(u.tree[i].Link.Focus)), " ")
}

// Retain the painted geometry for hit testing and for the fast path which
// repaints just the animated activity line between streaming events.
type foldFrame struct {
	paneGeometry
	prefix, suffix []string
	dots           map[cell]int // source cell -> child column
}

func (f foldFrame) wrap(line string, y int) string {
	if f.prefix == nil {
		return line
	}
	if f.suffix[y] != "" {
		line += reset + strings.Repeat(" ", max(0, f.width-ansi.StringWidth(line))) + f.suffix[y]
	}
	return f.prefix[y] + line
}

func (u *app) foldMouse(x, y, code int, down bool) bool {
	f := &u.folds
	if f.end == 0 || x >= f.left && x < f.left+f.width {
		return false
	}
	i := f.first + x/foldWidth
	if x >= f.left+f.width {
		i = u.active + 1 + (x-f.left-f.width)/foldWidth
	}
	if i < f.first || i >= f.end {
		return true
	}
	child, hit := f.dots[cell{y, x}]
	switch {
	case code == 35 && !u.blurred:
		if hit {
			i = child
		}
		u.peek = fmt.Sprintf("%d  %s", i+1, u.columnTitle(i))
	case code == 0 && down:
		if hit {
			node := u.tree[child]
			if node.Parent == u.active {
				u.focusTopic(child, nil)
			} else {
				u.focusTopic(node.Parent, &topicPosition{link: node.Link})
			}
		} else {
			u.focusTopic(i, nil)
		}
	case code == 64 || code == 65:
		step := 1
		if code == 64 {
			step = -1
		}
		u.offsets[i] = max(0, u.offsets[i]+step)
	}
	return true
}

func (u *app) frameTopics(body []string, x, y int, t timeline, start, visible int) ([]string, int, int) {
	if len(u.tree) < 2 {
		return body, x, y
	}
	g := u.pane()
	h := u.screen.Height
	f := foldFrame{paneGeometry: g, prefix: make([]string, h), suffix: make([]string, h), dots: make(map[cell]int)}
	path := make(map[int]bool)
	for i := u.active; i > 0; i = u.tree[i].Parent {
		path[i] = true
	}
	for i := g.first; i < g.end; i++ {
		if i != u.active {
			f.drawFold(u, i, path)
		}
	}
	if u.active+1 < g.end {
		f.drawSources(u, t, start, visible)
	}
	rows := make([]string, h)
	copy(rows[g.top:], body)
	if g.top > 0 {
		rows[0] = u.topicHeading(g.width)
	}
	for r := range rows {
		rows[r] = f.wrap(rows[r], r)
	}
	u.folds = f
	if u.activityRow >= 0 {
		u.activityRow += g.top
	}
	for i := range u.placements {
		u.placements[i].X += g.left
		u.placements[i].Y += g.top
	}
	if y >= 0 {
		y += g.top
	}
	return rows, x + g.left, y
}

func (u *app) topicHeading(width int) string {
	name := u.columnTitle(u.active)
	if u.active != 0 {
		name = "↳ " + name
	}
	if u.peek != "" {
		name = u.peek
	}
	count := fmt.Sprintf(" %d/%d ", u.active+1, len(u.tree))
	room := width - ansi.StringWidth(count)
	if room < 2 {
		return ansi.Truncate(dim+count, width, "…")
	}
	name = ansi.Truncate(" "+name, room, "…")
	return accent + name + reset + strings.Repeat(" ", max(0, room-ansi.StringWidth(name))) + dim + count + reset
}

func (f *foldFrame) drawFold(u *app, i int, path map[int]bool) {
	left := i < u.active
	center := (i-f.first)*foldWidth + 1
	if !left {
		center = f.left + f.width + (i-u.active-1)*foldWidth + 2
	}
	children := u.children[i]
	room := len(f.prefix) - f.top - 2
	offset, scrolled := u.offsets[i]
	if !scrolled && len(children) > room {
		for j, child := range children {
			if path[child] {
				offset = max(0, j-room/2)
				break
			}
		}
	}
	offset = min(offset, max(0, len(children)-room))
	u.offsets[i] = offset
	stride := min(2, max(1, room/max(1, len(children))))
	divider := rule + "│" + reset
	for r := range f.prefix {
		content, border := "   ", divider
		switch {
		case f.top > 0 && r == 0:
			color := dim
			if i == 0 || path[i] {
				color = accent
			}
			n := strconv.Itoa(i + 1)
			if len(n) == 1 {
				n = " " + n
			}
			content = color + fmt.Sprintf("%-3.3s", n) + reset
		case r == f.top && offset > 0:
			content = dim + " ↑ " + reset
		case r == len(f.prefix)-1 && offset+room < len(children):
			content = dim + " ↓ " + reset
		case r > f.top && (r-f.top-1)%stride == 0:
			j := offset + (r-f.top-1)/stride
			if j < len(children) && j < offset+room {
				child := children[j]
				color := dim
				if path[child] {
					color = accent
				}
				at := cell{r, center}
				content = color + " ● " + reset
				if child == i+1 && child < f.end {
					content = color + " ●─" + reset
					if left {
						border = color + "┤" + reset
					}
				} else if child != i+1 && child+1 < 100 {
					// Identify a skipped sibling without routing a line across chat.
					at.col--
					content = color + fmt.Sprintf("●%2d", child+1) + reset
				}
				f.dots[at] = child
			}
		}
		if left {
			f.prefix[r] += content + border
		} else {
			f.suffix[r] += border + content
		}
	}
}

// In the open conversation the dot belongs alongside the actual paragraph,
// not at a second endpoint or pinned to the top when it scrolls out of view.
func (f *foldFrame) drawSources(u *app, t timeline, start, visible int) {
	for _, child := range u.children[u.active] {
		link := u.tree[child].Link
		for _, p := range t.paragraphs {
			if p.first >= start+visible {
				break
			}
			if p.end <= start || !p.matches(link) {
				continue
			}
			r := f.top + max(0, p.first-start)
			f.dots[cell{r, f.left + f.width}] = child
			f.suffix[r] = accent + "●" + reset + strings.TrimPrefix(f.suffix[r], rule+"│"+reset)
			break
		}
	}
}
