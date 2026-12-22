package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
)

// Keep one readable conversation. Shrink the folds first, then slide a
// window over the tree; focusing either edge reveals the next column.
type paneGeometry struct {
	left, top, width, height int
	first, end, step         int
}

func (u *app) pane() paneGeometry {
	w, h := u.screen.Width, u.screen.Height
	g := paneGeometry{width: w, height: h}
	n := len(u.tree) - 1
	if n <= 0 {
		return g
	}
	if h >= 10 {
		g.top, g.height = 2, h-2
	}
	budget := min(w-10, max(10, w*2/5))
	if budget < 5 {
		return g
	}
	g.step = min(10, max(5, budget/n))
	count := min(budget/g.step, n)
	g.first = max(0, min(u.active-(count+1)/2, n-count))
	g.end = g.first + count + 1
	g.left = (u.active - g.first) * g.step
	g.width -= count * g.step
	return g
}

func (g paneGeometry) column(i, active int) (label, center, divider int) {
	if i < active {
		label = (i - g.first) * g.step
		divider = label + g.step - 1
	} else {
		divider = g.left + g.width + (i-active-1)*g.step
		label = divider + 1
	}
	return label, label + (g.step-1)/2, divider
}

type topicDot struct {
	position topicPosition
	label    string
}

// A message normally occupies one dot. Split a reply with several children
// into one target per branching paragraph, in reading order.
func (u *app) foldView(i int) *topicView {
	s := u.tree[i].Session
	v := u.views[s.ID]
	if v == nil {
		v = &topicView{offset: -1}
		u.views[s.ID] = v
	}
	if v.dots != nil {
		return v
	}
	v.dots = topicDots(s.Visible(), u.tree, s.ID)
	return v
}

func topicDots(log []Item, tree []session.TopicNode, id string) []topicDot {
	links := map[int][]session.Topic{}
	for _, node := range tree {
		if node.Link.Root == id {
			links[node.Link.Reply] = append(links[node.Link.Reply], node.Link)
		}
	}
	dots := []topicDot{}
	message, reply := 0, 0
	for _, e := range log {
		switch e.String("type") {
		case "user":
			if e.Bool("context_only") {
				continue
			}
		case "assistant":
			reply++
		default:
			continue
		}
		message++
		if children := links[reply]; e.String("type") == "assistant" && len(children) > 0 {
			slices.SortFunc(children, func(a, b session.Topic) int { return cmp.Compare(a.Paragraph, b.Paragraph) })
			for _, t := range children {
				dots = append(dots, topicDot{topicPosition{message: message, link: t}, topicLabel(t.Focus)})
			}
		} else {
			dots = append(dots, topicDot{topicPosition{message: message}, topicLabel(e.String("text"))})
		}
	}
	return dots
}

func topicLabel(s string) string {
	return ansi.Truncate(strings.Join(strings.Fields(text(s)), " "), 160, "…")
}

func (u *app) columnTitle(i int) string {
	if i == 0 {
		return "Root"
	}
	return topicLabel(u.tree[i].Link.Focus)
}

// Retain the painted geometry for hit testing and for the fast path which
// repaints just the animated activity line between streaming events.
type foldHit struct {
	topicDot
	column int
}

type foldFrame struct {
	paneGeometry
	prefix, suffix []string
	dots           map[cell]foldHit
}

func (f foldFrame) wrap(line string, y int) string {
	if f.prefix == nil {
		return line
	}
	line = f.prefix[y] + line
	if f.suffix[y] != "" {
		line += reset + strings.Repeat(" ", max(0, f.left+f.width-ansi.StringWidth(line))) + f.suffix[y]
	}
	return line
}

func (u *app) foldMouse(x, y, code int, down bool) bool {
	f := &u.folds
	if f.step == 0 || x >= f.left && x < f.left+f.width {
		return false
	}
	i := f.first + x/f.step
	if x >= f.left+f.width {
		i = u.active + 1 + (x-f.left-f.width)/f.step
	}
	if i < f.first || i >= f.end {
		return true
	}
	dot, hit := f.dots[cell{y, x}]
	switch {
	case code == 35 && !u.blurred:
		u.peek = u.columnTitle(i)
		if hit {
			u.peek = dot.label
		}
	case code == 0 && down:
		var jump *topicPosition
		if hit {
			i, jump = dot.column, &dot.position
		}
		u.focusTopic(i, jump)
	case code == 64 || code == 65:
		v := u.foldView(i)
		if code == 64 {
			v.offset--
		} else {
			v.offset++
		}
		v.offset = max(0, v.offset)
	}
	return true
}

// The two header rows provide a label and a lane for links which skip
// siblings. All other drawing stays outside the conversation rectangle.
type foldMap struct {
	foldFrame
	grid    [][]string
	path    map[string]bool
	anchors map[string]cell
	lines   map[cell]stroke
}

func (u *app) frameTopics(body []string, x, y int, t timeline, start, visible int) ([]string, int, int) {
	if len(u.tree) < 2 {
		return body, x, y
	}
	g := u.pane()
	w, h := u.screen.Width, u.screen.Height
	m := foldMap{
		foldFrame: foldFrame{paneGeometry: g, prefix: make([]string, h), suffix: make([]string, h), dots: make(map[cell]foldHit)},
		grid:      make([][]string, h), path: map[string]bool{}, anchors: map[string]cell{}, lines: map[cell]stroke{},
	}
	for r := range m.grid {
		m.grid[r] = make([]string, w)
		for c := range m.grid[r] {
			m.grid[r][c] = " "
		}
	}
	for i := u.active; i >= 0; i = u.tree[i].Parent {
		m.path[u.tree[i].Session.ID] = true
	}
	for i := g.first; i < g.end; i++ {
		if i != u.active {
			m.drawFold(u, i)
		}
	}
	rows := make([]string, h)
	copy(rows[g.top:], body)
	if g.top > 0 {
		m.drawLinks(u, t, start, visible)
		rows[0] = u.topicHeading(g.width)
		rows[1] = strings.Join(m.grid[1][g.left:g.left+g.width], "")
	}
	for r := range rows {
		m.prefix[r] = strings.Join(m.grid[r][:g.left], "")
		m.suffix[r] = strings.Join(m.grid[r][g.left+g.width:], "")
		rows[r] = m.wrap(rows[r], r)
	}
	u.folds = m.foldFrame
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
		name = "◉ " + u.peek
	}
	count := fmt.Sprintf(" %d/%d ", u.active+1, len(u.tree))
	if width >= 42 {
		count = " Shift ← → ·" + count
	}
	room := width - ansi.StringWidth(count)
	if room < 2 {
		return ansi.Truncate(dim+count, width, "…")
	}
	name = ansi.Truncate(" "+name, room, "…")
	return accent + bold + name + reset + strings.Repeat(" ", room-ansi.StringWidth(name)) + dim + count + reset
}

func (m *foldMap) drawFold(u *app, i int) {
	label, center, divider := m.column(i, u.active)
	for r := range m.grid {
		m.grid[r][divider] = rule + "│" + reset
	}
	if m.top > 0 {
		name := ansi.Truncate(u.columnTitle(i), m.step-1, "…")
		color := dim
		if m.path[u.tree[i].Session.ID] {
			color = accent
		}
		w := ansi.StringWidth(name)
		label += (m.step - 1 - w) / 2
		m.grid[0][label] = color + name + reset
		clear(m.grid[0][label+1 : label+max(1, w)])
	}
	v := u.foldView(i)
	first := m.top + 1
	room := len(m.grid) - first - 1
	if v.offset < 0 {
		v.offset = max(0, len(v.dots)-room)
		for j, dot := range v.dots {
			if m.path[dot.position.link.Branch] {
				v.offset = max(0, j-room/2)
				break
			}
		}
	}
	v.offset = min(v.offset, max(0, len(v.dots)-room))
	stride := min(3, max(1, room/max(1, len(v.dots))))
	if v.offset > 0 {
		m.grid[first-1][center-1] = dim + "↑" + reset
	}
	if v.offset+room < len(v.dots) {
		m.grid[len(m.grid)-1][center] = dim + "↓" + reset
	}
	for j, dot := range v.dots[v.offset:min(len(v.dots), v.offset+room)] {
		at := cell{first + j*stride, center}
		m.dots[at] = foldHit{dot, i}
		m.grid[at.row][center] = dim + "○" + reset
		if id := dot.position.link.Branch; id != "" {
			m.anchors[id] = at
			m.grid[at.row][center] = dim + "●" + reset
		}
	}
}

func (m *foldMap) drawLinks(u *app, t timeline, start, visible int) {
	for i := m.first; i < m.end; i++ {
		node := u.tree[i]
		if node.Parent < m.first {
			continue
		}
		from, ok := m.anchors[node.Session.ID]
		if node.Parent == u.active {
			for _, p := range t.paragraphs {
				if p.matches(node.Link) {
					from = cell{m.top + max(0, min(visible-1, p.first-start)), m.left + m.width}
					ok = true
					break
				}
			}
		}
		if !ok {
			continue
		}
		// An endpoint on the active pane's divider can belong to a
		// non-adjacent column. Follow its actual link, not the next fold.
		dot := topicDot{topicPosition{link: node.Link}, topicLabel(node.Link.Focus)}
		if node.Parent == u.active {
			m.dots[from] = foldHit{dot, i}
		}
		to := cell{m.top, m.left - 1}
		target := node.Parent
		if i != u.active {
			_, to.col, _ = m.column(i, u.active)
			target = i
		}
		m.dots[to] = foldHit{dot, target}
		m.connect(from, to, i > node.Parent+1, m.path[node.Session.ID] || node.Parent == u.active)
	}
	for at, line := range m.lines {
		color := rule
		if line.active {
			color = accent
		}
		m.grid[at.row][at.col] = color + line.glyph() + reset
	}
}

// OR the sides of each terminal cell so overlapping elbows form junctions
// instead of erasing a sibling's connection. Dots take precedence.
type stroke struct {
	sides  int
	active bool
}

const (
	up = 1 << iota
	right
	down
	left
	point
)

func (s stroke) glyph() string {
	if s.sides&point != 0 {
		return "●"
	}
	return [...]string{
		up | right: "╰", up | down: "│", up | left: "╯",
		right | down: "╭", right | left: "─", down | left: "╮",
		up | right | down: "├", up | right | left: "┴", up | down | left: "┤",
		right | down | left: "┬", up | right | down | left: "┼",
	}[s.sides]
}

func (m *foldMap) connect(from, to cell, skip, active bool) {
	put := func(row, col, sides int) {
		at := cell{row, col}
		old := m.lines[at]
		m.lines[at] = stroke{old.sides | sides, old.active || active}
	}
	lane := to.row
	elbow := min(from.col+2, to.col-1)
	if skip {
		lane--
		elbow = from.col + 1
	}
	for c := from.col + 1; c < elbow; c++ {
		put(from.row, c, left|right)
	}
	if from.row == lane {
		put(lane, elbow, left|right)
	} else {
		put(from.row, elbow, left|up)
		for r := lane + 1; r < from.row; r++ {
			put(r, elbow, down|up)
		}
		put(lane, elbow, down|right)
	}
	for c := elbow + 1; c < to.col; c++ {
		put(lane, c, left|right)
	}
	if skip {
		put(lane, to.col, left|down)
	}
	put(from.row, from.col, point)
	put(to.row, to.col, point)
}
