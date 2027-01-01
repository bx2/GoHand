// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Flowchart layout engine: longest-path ranks, barycenter crossing
// ABOUTME: reduction, coordinate relaxation, placement plans, and box drawing.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import (
	"math"
	"slices"
	"sort"
)

// satSub subtracts with usize semantics: results clamp at zero.
func satSub(a, b int) int {
	if a < b {
		return 0
	}
	return a - b
}

// absDiff mirrors usize abs_diff.
func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

// oversize says a layout exceeded a safety limit (mermaid.rs:54).
type oversize struct {
	reason FallbackReason
	width  int
}

// Opposite directions on the same axis only mirror the canvas, so one
// more layout covers all possible widths. Never discard a fitting original.
func renderGraph(g *graph, kind string, options Options, layout func(*graph, int) (Art, oversize)) (Art, FallbackReason, bool) {
	if options.RejectCombiningMarks && g.hasCombiningMarks() {
		return Art{}, FallbackUnsupported, true
	}
	attempt := func() (Art, oversize) {
		art, ov := layout(g, options.layoutLimit())
		if w := options.checkRows(art); w > 0 {
			return Art{}, oversize{reason: FallbackTooWide, width: w}
		}
		return art, ov
	}
	art, ov := attempt()
	// An overwide layout can still have blocked labels. Try the other
	// axis, but only advertise a width that would actually render.
	if options.TryAlternate && options.MaxWidth > 0 && ov.width > options.MaxWidth {
		if g.dir == dirDown || g.dir == dirUp {
			g.dir = dirRight
		} else {
			g.dir = dirDown
		}
		alt, other := attempt()
		if other.reason == FallbackNone || (other.reason == FallbackTooWide && other.width < ov.width) {
			art, ov = alt, other
		}
	}
	if ov.reason == FallbackTooWide {
		return Art{RequiredWidth: ov.width}, ov.reason, true
	}
	if ov.reason != FallbackNone {
		return Art{}, ov.reason, true
	}
	art.DiagramType = kind
	return art, FallbackNone, true
}

// placed is a node's final box geometry: top-left corner, size, center, and
// rank (mermaid.rs:1719).
type placed struct {
	x, y   int
	w, h   int
	cx, cy int
	rank   int
}

// nodeSizes carries per-node drawn box sizes and layout footprints including
// self-loop reservations (mermaid.rs:1729).
type nodeSizes struct {
	boxW       []int
	boxH       []int
	layW       []int
	layH       []int
	extraH     []int
	selfLabelW []int
}

// nodeExtra augments a node at draw time (mermaid.rs:1757): the zero value
// is a plain wrapped-label box; frame holds a pre-rendered subgraph canvas;
// compartments holds class/ER box sections.
type nodeExtra struct {
	frame        *canvas
	compartments [][]string
}

// routePlan is the placement output consumed by edge routing
// (mermaid.rs:2390): canvas size, the first row/column past each rank band,
// per-edge bus slots for forward-adjacent jogs, and per-edge lane slots for
// everything else.
type routePlan struct {
	canvasW  int
	canvasH  int
	bandEnd  []int
	edgeBus  []int
	laneBase int
	lanes    []trackSpan
	edgeLane []int
}

// layoutFlowchart lays out a groupless graph and converts the canvas to art,
// flipping for BT/RL after rendering so text stays readable (mermaid.rs:1738).
func layoutFlowchart(g *graph, maxWidth int) (Art, oversize) {
	extras := make([]nodeExtra, len(g.nodes))
	c, ov := layoutCanvas(g, extras, maxWidth)
	if ov.reason != FallbackNone {
		return Art{}, ov
	}
	switch g.dir {
	case dirUp:
		c.flipVertical()
	case dirLeft:
		c.flipHorizontal()
	}
	return canvasArt(c), oversize{}
}

// canvasArt converts a finalized canvas into Art rows. A fully blank row
// keeps an empty styled line so concatenated span text always equals the
// trimmed plain line (PORTING.md section 7; upstream emits a full-width
// space span there, mermaid.rs:1576).
func canvasArt(c *canvas) Art {
	lines, plainLines := c.toLines()
	return Art{Lines: lines, PlainLines: plainLines, canvasWidth: c.w}
}

// layoutCanvas is the master TD/LR layout (mermaid.rs:1763): rank, order,
// size, and place every node, enforce the width and cell caps, draw nodes in
// index order, then route edges in insertion order.
func layoutCanvas(g *graph, extras []nodeExtra, maxWidth int) (*canvas, oversize) {
	n := len(g.nodes)
	if n == 0 {
		return nil, oversize{reason: FallbackOversize}
	}

	ranks := computeRanks(g)
	maxRank := 0
	for _, r := range ranks {
		maxRank = max(maxRank, r)
	}
	byRank := make([][]int, maxRank+1)
	for idx, r := range ranks {
		byRank[r] = append(byRank[r], idx)
	}
	orderRanks(byRank, g.edges, ranks)

	wrapped := make([][]string, n)
	for i := range g.nodes {
		wrapped[i] = wrapLabel(g.nodes[i].label, wrapWidth, maxLines)
	}
	boxW := make([]int, n)
	boxH := make([]int, n)
	for i := 0; i < n; i++ {
		switch {
		case extras[i].frame != nil:
			sub := extras[i].frame
			titleW := stringWidth(fitLabel(g.nodes[i].label, wrapWidth))
			boxW[i] = max(sub.w+2, titleW+4)
			boxH[i] = sub.h + 2
		case extras[i].compartments != nil:
			m := 1
			rows, filled := 0, 0
			for _, section := range extras[i].compartments {
				for _, l := range section {
					m = max(m, stringWidth(l))
				}
				rows += len(section)
				if len(section) > 0 {
					filled++
				}
			}
			boxW[i] = m + 2*pad + 2
			boxH[i] = rows + satSub(filled, 1) + 2
		default:
			m := 1
			for _, l := range wrapped[i] {
				m = max(m, stringWidth(l))
			}
			boxW[i] = m + 2*pad + 2
			boxH[i] = len(wrapped[i]) + 2
		}
	}

	extraH := make([]int, n)
	selfLabelW := make([]int, n)
	for _, e := range g.edges {
		if e.from == e.to {
			extraH[e.from] = 2
			if e.label != "" {
				selfLabelW[e.from] = max(selfLabelW[e.from], min(e.labelWidth(), maxLabel))
			}
		}
	}
	for i := 0; i < n; i++ {
		if extraH[i] > 0 {
			boxW[i] = max(boxW[i], 7)
		}
	}
	layW := make([]int, n)
	layH := make([]int, n)
	for i := 0; i < n; i++ {
		layW[i] = boxW[i]
		if selfLabelW[i] > 0 {
			layW[i] += 2 * (selfLabelW[i] + 3)
		}
		layH[i] = boxH[i] + extraH[i]
	}
	sizes := nodeSizes{
		boxW:       boxW,
		boxH:       boxH,
		layW:       layW,
		layH:       layH,
		extraH:     extraH,
		selfLabelW: selfLabelW,
	}

	pl := make([]placed, n)

	// BT/RL reuse the TD/LR layout, then flip the finished canvas (so text
	// stays readable) into the bottom-up / right-to-left orientation.
	vertical := g.dir == dirDown || g.dir == dirUp
	branches, ok := planBranches(g, ranks, byRank, &sizes, vertical)
	if !ok {
		return nil, oversize{reason: FallbackUnsupported}
	}
	var plan routePlan
	if vertical {
		plan = placeTD(ranks, maxRank, byRank, &sizes, g, pl, branches)
	} else {
		plan = placeLR(ranks, maxRank, byRank, &sizes, g, pl, branches)
	}
	canvasW, canvasH := plan.canvasW, plan.canvasH
	if !branches.clearForks(g, pl, vertical) {
		return nil, oversize{reason: FallbackUnsupported}
	}

	// Overflow-free equivalent of saturating_mul(w, h) > maxCanvasCells.
	if canvasH > 0 && canvasW > maxCanvasCells/canvasH {
		return nil, oversize{reason: FallbackOversize}
	}
	if maxWidth > 0 && canvasW > maxWidth {
		if !plan.canSuggestWidth(g, vertical, pl, branches, wrapped, extras) {
			return nil, oversize{reason: FallbackUnsupported, width: canvasW}
		}
		return nil, oversize{reason: FallbackTooWide, width: canvasW}
	}

	c := newCanvas(canvasW, canvasH)
	for i := 0; i < n; i++ {
		switch {
		case extras[i].frame != nil:
			drawFrame(c, &pl[i], g.nodes[i].label, extras[i].frame)
		case extras[i].compartments != nil:
			drawClassBox(c, &pl[i], extras[i].compartments)
		default:
			if g.dir == dirUp {
				// The final vertical flip should reverse ranks, not label lines.
				slices.Reverse(wrapped[i])
			}
			drawBox(c, &pl[i], wrapped[i], g.nodes[i].shape)
		}
	}
	for i := range g.edges {
		e := &g.edges[i]
		switch e.line {
		case lineDotted:
			c.curStyle = styDot
		case lineThick:
			c.curStyle = styThick
		default:
			c.curStyle = stySolid
		}
		if e.from == e.to {
			routeSelf(c, &pl[e.from], e)
			continue
		}
		from, to := &pl[e.from], &pl[e.to]
		adjacent := to.rank == from.rank+1
		bus := plan.bandEnd[from.rank] + branches.reserve[from.rank] + plan.edgeBus[i]
		fork, split := branches.forks[from.rank]
		if split && fork.early == i {
			bus = plan.bandEnd[from.rank] + fork.offset
		}
		labelAt := 0
		if branches.source[i] {
			labelAt = plan.bandEnd[from.rank]
			if split && fork.labeled == i {
				// Routing reveals which side of the stem is free.
				wire := *e
				wire.label = ""
				e = &wire
			}
		}
		lane := plan.laneBase + plan.edgeLane[i]
		switch {
		case vertical && adjacent:
			routeForward(c, from, to, e, bus, labelAt)
		case vertical:
			routeBack(c, from, to, e, lane)
		case adjacent:
			routeForwardLR(c, from, to, e, bus, labelAt)
		default:
			routeBackLR(c, from, to, e, lane)
		}
	}

	for _, fork := range branches.forks {
		e := &g.edges[fork.labeled]
		from := pl[e.from]
		start := plan.bandEnd[from.rank] + fork.offset + 1
		label := e.fittedLabel()
		if vertical {
			if !placeLabel(c, label, start, fork.labelX) {
				return nil, oversize{reason: FallbackUnsupported}
			}
		} else {
			row := from.cy - 1
			if c.mask[c.idx(start, row)] != 0 {
				row = from.cy + 1
			}
			if !placeLabel(c, label, row, start) {
				return nil, oversize{reason: FallbackUnsupported}
			}
		}
	}

	// Return lanes can be shared. Place their labels after routing so a
	// later edge cannot cross the text or hide part of a condition.
	for _, span := range plan.lanes {
		e := &g.edges[span.edge]
		if e.label == "" {
			continue
		}
		label := e.fittedLabel()
		x, y := plan.returnLabelPosition(span, pl, vertical, labelCells(label))
		if !placeLabel(c, label, y, x) {
			return nil, oversize{reason: FallbackUnsupported, width: canvasW}
		}
	}

	c.finalizeMask()
	return c, oversize{}
}

// The canvas writes each rune separately, even when a terminal joins them.
func labelCells(label string) int {
	w := 0
	for _, ch := range label {
		w += max(charWidth(ch), 1)
	}
	return w
}

// Joined glyphs can spill beyond a box into the right-hand return lanes.
func (extra nodeExtra) textOverflows(label string, lines []string, width int) bool {
	if extra.frame != nil {
		title := fitLabel(label, satSub(width, 4))
		return labelCells(title) > stringWidth(title)
	}
	overflows := func(s string) bool { return labelCells(s) > stringWidth(s) }
	if extra.compartments == nil {
		return slices.ContainsFunc(lines, overflows)
	}
	for _, section := range extra.compartments {
		if slices.ContainsFunc(section, overflows) {
			return true
		}
	}
	return false
}

func (p routePlan) returnLabelPosition(span trackSpan, pl []placed, vertical bool, w int) (x, y int) {
	lane := p.laneBase + p.edgeLane[span.edge]
	if vertical {
		return lane - w - 1, pl[span.to].cy - 1
	}
	return (span.s + span.e + 1 - w) / 2, lane - 1
}

// Check return labels without allocating an overwide canvas. A vertical
// return label sits one row above its target and can share that row with
// a forward label on a neighboring node of a different height.
func (p routePlan) canSuggestWidth(g *graph, vertical bool, pl []placed, branches branchPlan, wrapped [][]string, extras []nodeExtra) bool {
	if !slices.ContainsFunc(p.lanes, func(s trackSpan) bool { return g.edges[s.edge].label != "" }) {
		return true
	}
	forwardEnd := make(map[int]int)
	if vertical {
		for i, extra := range extras {
			if extra.textOverflows(g.nodes[i].label, wrapped[i], pl[i].w) {
				return false
			}
		}
		for i, e := range g.edges {
			if e.label == "" {
				continue
			}
			to := pl[e.to]
			w := labelCells(e.fittedLabel())
			if w > min(e.labelWidth(), maxLabel) {
				return false
			}
			if !branches.source[i] && to.rank == pl[e.from].rank+1 {
				forwardEnd[to.y-1] = max(forwardEnd[to.y-1], to.cx+w)
			}
		}
	}
	type interval struct{ left, right int }
	labels := make(map[int][]interval)
	for _, span := range p.lanes {
		e := &g.edges[span.edge]
		if e.label == "" {
			continue
		}
		w := labelCells(e.fittedLabel())
		x, y := p.returnLabelPosition(span, pl, vertical, w)
		right := x + w - 1
		if x < 0 || y < 0 || right >= p.canvasW || vertical && forwardEnd[y] >= x {
			return false
		}
		if p.crossesReturn(vertical, y, x, right) {
			return false
		}
		for _, other := range labels[y] {
			if x <= other.right && other.left <= right {
				return false
			}
		}
		labels[y] = append(labels[y], interval{x, right})
	}
	return true
}

// Return labels lie outside the node area. Each route has a segment along
// its lane and two arms back to the nodes at the ends of the span.
func (p routePlan) crossesReturn(vertical bool, row, left, right int) bool {
	for _, span := range p.lanes {
		lane := p.laneBase + p.edgeLane[span.edge]
		if vertical {
			if row < span.s || row > span.e || lane < left {
				continue
			}
			if lane <= right || row == span.s || row == span.e {
				return true
			}
		} else {
			if right < span.s || left > span.e || lane < row {
				continue
			}
			if lane == row || left <= span.s || right >= span.e {
				return true
			}
		}
	}
	return false
}

// busSpansTD collects forward-adjacent edges out of rank r that jog
// sideways: with exact any center difference counts (LR), otherwise one-cell
// jogs snap straight and need no bus (mermaid.rs:2144).
func busSpansTD(g *graph, ranks, centers []int, r int, exact bool) []trackSpan {
	var out []trackSpan
	for i, e := range g.edges {
		if e.from == e.to || ranks[e.from] != r || ranks[e.to] != r+1 {
			continue
		}
		var jogs bool
		if exact {
			jogs = centers[e.from] != centers[e.to]
		} else {
			jogs = absDiff(centers[e.from], centers[e.to]) > 1
		}
		if !jogs {
			continue
		}
		out = append(out, trackSpan{
			s:    min(centers[e.from], centers[e.to]),
			e:    max(centers[e.from], centers[e.to]),
			from: e.from,
			to:   e.to,
			edge: i,
		})
	}
	return out
}

// laneSpans collects the non-forward-adjacent edges (backward, same-rank, or
// rank-skipping) as spans over the placed centers (mermaid.rs:2171).
func laneSpans(g *graph, ranks []int, pl []placed, vertical bool) []trackSpan {
	var out []trackSpan
	for i, e := range g.edges {
		if e.from == e.to || ranks[e.to] == ranks[e.from]+1 {
			continue
		}
		var a, b int
		if vertical {
			a, b = min(pl[e.from].cy, pl[e.to].cy), max(pl[e.from].cy, pl[e.to].cy)
		} else {
			a, b = min(pl[e.from].cx, pl[e.to].cx), max(pl[e.from].cx, pl[e.to].cx)
		}
		out = append(out, trackSpan{s: a, e: b, from: e.from, to: e.to, edge: i})
	}
	return out
}

// Incoming edges share the last segment. Label them on their separate
// source branches, reserving room between the rank and the first bus.
type branchPlan struct {
	forks   map[int]forkPlan // keyed by source rank
	source  []bool           // indexed by edge
	reserve []int            // rows (TD) or columns (LR) per rank
}

type forkPlan struct {
	labeled, early int // edge indices
	offset         int // rows before the early bus
	labelX         int // vertical label column after placement
}

func planBranches(g *graph, ranks []int, byRank [][]int, sizes *nodeSizes, vertical bool) (branchPlan, bool) {
	p := branchPlan{
		source: make([]bool, len(g.edges)), reserve: make([]int, len(byRank)),
		forks: make(map[int]forkPlan),
	}

	incoming := make([]int, len(ranks))
	outgoing := make([][]int, len(ranks))
	for i, e := range g.edges {
		if ranks[e.to] == ranks[e.from]+1 {
			incoming[e.to]++
			outgoing[e.from] = append(outgoing[e.from], i)
		}
	}
	widths := make([]int, len(ranks))
	for i, e := range g.edges {
		r := ranks[e.from]
		if ranks[e.to] != r+1 || e.label == "" {
			continue
		}
		w := min(e.labelWidth(), maxLabel)
		if incoming[e.to] < 2 {
			// A fan-out labels the destination stems instead.
			widths[e.to] = max(widths[e.to], w)
			continue
		}
		out := outgoing[e.from]
		if _, exists := p.forks[r]; exists && (!vertical || len(out) > 1) {
			return branchPlan{}, false
		}
		if len(out) > 1 {
			// This layout reserves one extra track per gap.
			if len(out) != 2 || (!vertical && p.reserve[r] != 0) {
				return branchPlan{}, false
			}
			early := out[0]
			if early == i {
				early = out[1]
			}
			sibling := g.edges[early]
			if sibling.to == e.to || sibling.label != "" {
				return branchPlan{}, false
			}
			p.forks[r] = forkPlan{labeled: i, early: early}
		}
		p.source[i] = true
		if vertical {
			if len(out) == 1 {
				p.reserve[r] = 1
			}
			widths[e.from] = max(widths[e.from], w)
		} else {
			p.reserve[r] = max(p.reserve[r], w+1)
		}
	}
	for r, fork := range p.forks {
		if vertical {
			for i, e := range g.edges {
				if p.source[i] && ranks[e.from] == r && labelCells(e.fittedLabel()) > min(e.labelWidth(), maxLabel) {
					return branchPlan{}, false
				}
			}
			// Other incoming labels sit above the split. The fork needs
			// one row for the early bus and one for its own label.
			fork.offset = p.reserve[r]
			p.forks[r] = fork
			p.reserve[r] += 2
			continue
		}
		// Horizontal self-loop labels can overlap the early bus.
		if slices.ContainsFunc(byRank[r], func(i int) bool { return sizes.selfLabelW[i] > 0 }) {
			return branchPlan{}, false
		}
		p.reserve[r]++
	}
	// Leave enough space between neighboring stems for the left label,
	// allowing for a one-cell snap at each end of the gap.
	if vertical {
		for _, row := range byRank {
			for j := 1; j < len(row); j++ {
				left, right := row[j-1], row[j]
				sizes.layW[left] = max(sizes.layW[left], 2*(widths[left]+3-gapX)-sizes.layW[right])
			}
		}
	}
	return p, true
}

// A straight sibling shares the labeled segment. A rightward
// turn in a vertical layout can cross the text itself.
func (p branchPlan) clearForks(g *graph, pl []placed, vertical bool) bool {
	for r, fork := range p.forks {
		e := &g.edges[fork.labeled]
		from, to := &pl[e.from], &pl[e.to]
		sibling := &pl[g.edges[fork.early].to]
		w := labelCells(e.fittedLabel())
		if w > min(e.labelWidth(), maxLabel) {
			return false
		}
		if vertical {
			x := forwardX(from, to)
			if sibling.cx == x {
				return false
			}
			if fork.labelX < x {
				if fork.labelX < 0 {
					return false
				}
				// A resize hint must also leave the label clear of the
				// other stems running through the gap.
				for _, other := range g.edges {
					a, b := &pl[other.from], &pl[other.to]
					if a.rank == r && b.rank == r+1 && other.from != e.from {
						if stem := forwardX(a, b); stem >= fork.labelX && stem < x {
							return false
						}
					}
				}
			}
		} else if sibling.cy == from.cy {
			return false
		}
	}
	return true
}

// placeTD places nodes for Down/Up graphs: x-centers from assign_positions,
// bus tracks between adjacent ranks, rank bands stacked vertically, and
// lanes appended to the right for non-adjacent edges (mermaid.rs:2194).
func placeTD(ranks []int, maxRank int, byRank [][]int, sizes *nodeSizes, g *graph, pl []placed, branches branchPlan) routePlan {
	centers := assignPositions(byRank, sizes.layW, gapX, g.edges, ranks)

	edgeBus := make([]int, len(g.edges))
	busTracks := make([]int, maxRank+1)
	for r := 0; r < maxRank; r++ {
		spans := busSpansTD(g, ranks, centers, r, false)
		if len(spans) == 0 {
			continue
		}
		assigned, count := assignTracks(spans)
		for _, a := range assigned {
			edgeBus[a.edge] = a.slot
		}
		busTracks[r] = count
	}

	rankH := make([]int, len(byRank))
	for r, row := range byRank {
		h := 3
		if len(row) > 0 {
			h = 0
			for _, i := range row {
				h = max(h, sizes.boxH[i]+sizes.extraH[i])
			}
		}
		rankH[r] = h
	}
	rankY := make([]int, maxRank+1)
	for r := 1; r <= maxRank; r++ {
		gap := max(gapY, busTracks[r-1]+1) + branches.reserve[r-1]
		rankY[r] = rankY[r-1] + rankH[r-1] + gap
	}
	canvasH := rankY[maxRank] + rankH[maxRank]
	bandEnd := make([]int, maxRank+1)
	for r := 0; r <= maxRank; r++ {
		bandEnd[r] = rankY[r] + rankH[r]
	}

	diagramW := 1
	for r, row := range byRank {
		for _, idx := range row {
			w, h := sizes.boxW[idx], sizes.boxH[idx]
			cx := centers[idx]
			x := satSub(cx, w/2)
			y := rankY[r] + (rankH[r]-h-sizes.extraH[idx])/2
			pl[idx] = placed{x: x, y: y, w: w, h: h, cx: cx, cy: y + h/2, rank: r}
			diagramW = max(diagramW, x+w)
			if sizes.extraH[idx] > 0 && sizes.selfLabelW[idx] > 0 {
				diagramW = max(diagramW, x+w+2+sizes.selfLabelW[idx])
			}
		}
	}

	contentW := diagramW
	for i, e := range g.edges {
		if e.from == e.to || e.label == "" {
			continue
		}
		lw := min(e.labelWidth(), maxLabel)
		if ranks[e.to] == ranks[e.from]+1 {
			if r := ranks[e.from]; branches.source[i] {
				if fork, ok := branches.forks[r]; ok && fork.labeled == i {
					x := forwardX(&pl[e.from], &pl[e.to])
					w := labelCells(e.fittedLabel())
					fork.labelX = x + 1
					if sibling := pl[g.edges[fork.early].to].cx; sibling > x && sibling <= x+w {
						fork.labelX = x - w
					}
					branches.forks[r] = fork
					contentW = max(contentW, fork.labelX+w)
					continue
				}
			}
			anchor := e.to
			if branches.source[i] {
				anchor = e.from
			}
			contentW = max(contentW, pl[anchor].cx+2+lw)
		} else {
			contentW = max(contentW, diagramW+lw+1)
		}
	}

	edgeLane := make([]int, len(g.edges))
	lanes := laneSpans(g, ranks, pl, true)
	canvasW, laneBase := contentW, 0
	if len(lanes) > 0 {
		assigned, count := assignTracks(lanes)
		for _, a := range assigned {
			edgeLane[a.edge] = a.slot
		}
		canvasW = contentW + 1 + count
		laneBase = contentW + 1
	}

	return routePlan{
		canvasW:  canvasW,
		canvasH:  canvasH,
		bandEnd:  bandEnd,
		edgeBus:  edgeBus,
		laneBase: laneBase,
		lanes:    lanes,
		edgeLane: edgeLane,
	}
}

// placeLR places nodes for Right/Left graphs: y-centers from
// assign_positions with one-row separation, rank columns stacked
// horizontally with label-aware gaps, and lanes appended below
// (mermaid.rs:2295).
func placeLR(ranks []int, maxRank int, byRank [][]int, sizes *nodeSizes, g *graph, pl []placed, branches branchPlan) routePlan {
	colW := make([]int, len(byRank))
	for r, row := range byRank {
		w := 0
		for _, i := range row {
			w = max(w, sizes.boxW[i])
		}
		colW[r] = w
	}

	maxLabelW := 0
	for i, e := range g.edges {
		if fork, ok := branches.forks[ranks[e.from]]; ok && fork.labeled == i {
			continue
		}
		if (e.from == e.to || ranks[e.to] == ranks[e.from]+1) && e.label != "" {
			maxLabelW = max(maxLabelW, min(e.labelWidth(), maxLabel))
		}
	}
	baseGap := max(gapX+1, maxLabelW+3)

	centers := assignPositions(byRank, sizes.layH, 1, g.edges, ranks)

	edgeBus := make([]int, len(g.edges))
	busTracks := make([]int, maxRank+1)
	for r := 0; r < maxRank; r++ {
		spans := busSpansTD(g, ranks, centers, r, true)
		if len(spans) == 0 {
			continue
		}
		assigned, count := assignTracks(spans)
		for _, a := range assigned {
			edgeBus[a.edge] = a.slot
		}
		busTracks[r] = count
	}

	// A rank may also contain labels that still follow the bus.
	after := make([]int, len(byRank))
	for i, e := range g.edges {
		r := ranks[e.from]
		if branches.reserve[r] > 0 && !branches.source[i] && ranks[e.to] == r+1 && e.label != "" {
			after[r] = max(after[r], edgeBus[i]+1+min(e.labelWidth(), maxLabel))
		}
	}
	rankX := make([]int, maxRank+1)
	for r := 1; r <= maxRank; r++ {
		gap := max(baseGap, branches.reserve[r-1]+max(busTracks[r-1], after[r-1])+1)
		rankX[r] = rankX[r-1] + colW[r-1] + gap
	}
	lastSelf := 0
	for _, i := range byRank[maxRank] {
		if sizes.extraH[i] > 0 && sizes.selfLabelW[i] > 0 {
			lastSelf = max(lastSelf, 2+sizes.selfLabelW[i])
		}
	}
	canvasW := rankX[maxRank] + colW[maxRank] + lastSelf
	bandEnd := make([]int, maxRank+1)
	for r := 0; r <= maxRank; r++ {
		bandEnd[r] = rankX[r] + colW[r]
	}

	diagramH := 1
	for r, row := range byRank {
		x := rankX[r]
		for _, idx := range row {
			w, h := sizes.boxW[idx], sizes.boxH[idx]
			cy := centers[idx]
			y := satSub(cy, (h+sizes.extraH[idx])/2)
			pl[idx] = placed{x: x, y: y, w: w, h: h, cx: x + w/2, cy: y + h/2, rank: r}
			diagramH = max(diagramH, y+h+sizes.extraH[idx])
		}
	}

	edgeLane := make([]int, len(g.edges))
	lanes := laneSpans(g, ranks, pl, false)
	canvasH, laneBase := diagramH, 0
	if len(lanes) > 0 {
		assigned, count := assignTracks(lanes)
		for _, a := range assigned {
			edgeLane[a.edge] = a.slot
		}
		canvasH = diagramH + 1 + count
		laneBase = diagramH + 1
	}

	return routePlan{
		canvasW:  canvasW,
		canvasH:  canvasH,
		bandEnd:  bandEnd,
		edgeBus:  edgeBus,
		laneBase: laneBase,
		lanes:    lanes,
		edgeLane: edgeLane,
	}
}

// drawBox draws a node box (mermaid.rs:2710): corners are set with the
// border class while the sides are mask-drawn — an upstream quirk leaves
// sides classed as Edge — then the whole rect is marked occupied and the
// wrapped label lines are centered inside with CONT continuation cells for
// wide glyphs.
func drawBox(c *canvas, p *placed, lines []string, sh shape) {
	x, y, w, h := p.x, p.y, p.w, p.h
	right := x + w - 1
	bottom := y + h - 1

	tl, tr, bl, br := '┌', '┐', '└', '┘'
	if sh == shapeRound || sh == shapeDiamond {
		tl, tr, bl, br = '╭', '╮', '╰', '╯'
	}
	c.set(x, y, tl, clsBorder)
	c.set(right, y, tr, clsBorder)
	c.set(x, bottom, bl, clsBorder)
	c.set(right, bottom, br, clsBorder)

	for cx := x + 1; cx < right; cx++ {
		c.addBits(cx, y, bitL|bitR)
		c.addBits(cx, bottom, bitL|bitR)
	}
	for cy := y + 1; cy < bottom; cy++ {
		c.addBits(x, cy, bitU|bitD)
		c.addBits(right, cy, bitU|bitD)
	}

	for cy := y; cy <= bottom; cy++ {
		for cx := x; cx <= right; cx++ {
			if c.inBounds(cx, cy) {
				c.occupied[c.idx(cx, cy)] = true
			}
		}
	}

	inner := max(satSub(w, 2*pad+2), 1)
	for li, line := range lines {
		row := y + 1 + li
		text := fitLabel(line, inner)
		cur := x + 1 + pad + satSub(inner, stringWidth(text))/2
		for _, ch := range text {
			cw := max(charWidth(ch), 1)
			c.set(cur, row, ch, clsText)
			// Wide glyphs (CJK, emoji) own a second column; mark it as a
			// continuation so the line builder doesn't emit a stray space.
			for k := 1; k < cw; k++ {
				c.set(cur+k, row, cont, clsText)
			}
			cur += cw
		}
	}
}

// headGlyph maps an edge head to its glyph; Triangle takes the hollow twin
// of the given arrow, None and Arrow keep the arrow itself (mermaid.rs:2793).
func headGlyph(h head, arrow rune) rune {
	switch h {
	case headCircle:
		return 'o'
	case headCross:
		return '×'
	case headDiamondFill:
		return '◆'
	case headDiamondOpen:
		return '◇'
	case headTriangle:
		switch arrow {
		case '▼':
			return '▽'
		case '▲':
			return '△'
		case '◄':
			return '◁'
		case '▶':
			return '▷'
		}
		return arrow
	default:
		return arrow
	}
}

// placeLabel writes an already fitted label and reports whether the whole
// label fit before the canvas edge or the first obstruction (mermaid.rs:2919).
func placeLabel(c *canvas, label string, row, startX int) bool {
	if !c.inBounds(startX, row) {
		return false
	}
	x := startX
	for _, ch := range label {
		cw := max(charWidth(ch), 1)
		if x+cw > c.w {
			return false
		}
		for k := 0; k < cw; k++ {
			i := c.idx(x+k, row)
			if c.ch[i] != ' ' || c.mask[i] != 0 || c.occupied[i] || c.cls[i] == clsEdgeLabel {
				return false
			}
		}
		c.set(x, row, ch, clsEdgeLabel)
		for k := 1; k < cw; k++ {
			c.set(x+k, row, cont, clsEdgeLabel)
		}
		x += cw
	}
	return true
}

// trackSpan is one bus/lane occupancy interval: cross-axis span [s, e],
// endpoint node indices, and the owning edge index (the tuple sorted by
// assignTracks, mermaid.rs:2398).
type trackSpan struct {
	s, e     int
	from, to int
	edge     int
}

// trackSlot maps an edge index to its assigned track slot.
type trackSlot struct {
	edge, slot int
}

// assignTracks packs spans into parallel tracks greedily in full-tuple
// lexicographic order (mermaid.rs:2398). A span joins the first track whose
// every member is separated by at least a two-column gap or shares the same
// source or target node (merging buses may overlap).
func assignTracks(spans []trackSpan) ([]trackSlot, int) {
	sorted := append([]trackSpan(nil), spans...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.s != b.s {
			return a.s < b.s
		}
		if a.e != b.e {
			return a.e < b.e
		}
		if a.from != b.from {
			return a.from < b.from
		}
		if a.to != b.to {
			return a.to < b.to
		}
		return a.edge < b.edge
	})
	var tracks [][]trackSpan
	out := make([]trackSlot, 0, len(sorted))
	for _, sp := range sorted {
		slot := -1
		for ti, members := range tracks {
			compatible := true
			for _, m := range members {
				if !(m.e+2 <= sp.s || sp.e+2 <= m.s || m.from == sp.from || m.to == sp.to) {
					compatible = false
					break
				}
			}
			if compatible {
				slot = ti
				break
			}
		}
		if slot < 0 {
			tracks = append(tracks, nil)
			slot = len(tracks) - 1
		}
		tracks[slot] = append(tracks[slot], sp)
		out = append(out, trackSlot{edge: sp.edge, slot: slot})
	}
	return out, len(tracks)
}

// forwardAdjacency builds parent and child lists from forward edges
// (ranks[to] > ranks[from], self edges excluded) in edge insertion order,
// keeping duplicates so parallel edges weight barycenters (mermaid.rs:2431).
func forwardAdjacency(n int, edges []edge, ranks []int) (parents, children [][]int) {
	parents = make([][]int, n)
	children = make([][]int, n)
	for _, e := range edges {
		if e.from != e.to && ranks[e.to] > ranks[e.from] {
			parents[e.to] = append(parents[e.to], e.from)
			children[e.from] = append(children[e.from], e.to)
		}
	}
	return parents, children
}

// orderRanks reorders nodes within each rank to minimize edge crossings
// (Sugiyama-style barycenter sweeps): exactly eight alternating down/up
// passes sort each rank by the mean position of its forward neighbours,
// refreshing positions row by row within a sweep, and keep the ordering with
// strictly the fewest crossings (mermaid.rs:2426).
func orderRanks(byRank [][]int, edges []edge, ranks []int) {
	n := len(ranks)
	if len(byRank) < 2 || n < 3 {
		return
	}
	parents, children := forwardAdjacency(n, edges, ranks)

	pos := make([]int, n)
	setRow := func(row []int) {
		for i, v := range row {
			pos[v] = i
		}
	}
	for _, row := range byRank {
		setRow(row)
	}

	best := cloneRows(byRank)
	bestCrossings := countCrossings(edges, ranks, pos)
	if bestCrossings == 0 {
		return
	}

	for it := 0; it < 8; it++ {
		if it%2 == 0 {
			for _, row := range byRank[1:] {
				sortByBarycenter(row, parents, pos)
				setRow(row)
			}
		} else {
			last := len(byRank) - 1
			for ri := last - 1; ri >= 0; ri-- {
				sortByBarycenter(byRank[ri], children, pos)
				setRow(byRank[ri])
			}
		}
		crossings := countCrossings(edges, ranks, pos)
		if crossings < bestCrossings {
			bestCrossings = crossings
			best = cloneRows(byRank)
		}
		if bestCrossings == 0 {
			break
		}
	}

	for i := range byRank {
		byRank[i] = best[i]
	}
}

func cloneRows(rows [][]int) [][]int {
	out := make([][]int, len(rows))
	for i, row := range rows {
		out[i] = append([]int(nil), row...)
	}
	return out
}

// sortByBarycenter stably sorts a rank row by each node's mean neighbour
// position, keeping the current order for ties and for nodes without
// neighbours (mermaid.rs:2488). Keys are finite and non-negative, so a `<`
// comparator under a stable sort matches Rust's total_cmp ordering.
func sortByBarycenter(row []int, neigh [][]int, pos []int) {
	type keyed struct {
		key float64
		v   int
	}
	ks := make([]keyed, len(row))
	for i, v := range row {
		key := float64(pos[v])
		if len(neigh[v]) > 0 {
			sum := 0.0
			for _, u := range neigh[v] {
				sum += float64(pos[u])
			}
			key = sum / float64(len(neigh[v]))
		}
		ks[i] = keyed{key, v}
	}
	sort.SliceStable(ks, func(i, j int) bool { return ks[i].key < ks[j].key })
	for i := range row {
		row[i] = ks[i].v
	}
}

// countCrossings counts pairwise wire crossings among forward-adjacent edges
// sharing a source rank; shared endpoints never count (mermaid.rs:2506).
func countCrossings(edges []edge, ranks, pos []int) int {
	type adjEdge struct {
		rank, pf, pt int
	}
	var adjacent []adjEdge
	for _, e := range edges {
		if e.from != e.to && ranks[e.to] == ranks[e.from]+1 {
			adjacent = append(adjacent, adjEdge{ranks[e.from], pos[e.from], pos[e.to]})
		}
	}
	crossings := 0
	for i, a := range adjacent {
		for _, b := range adjacent[i+1:] {
			if a.rank == b.rank && ((a.pf < b.pf && a.pt > b.pt) || (a.pf > b.pf && a.pt < b.pt)) {
				crossings++
			}
		}
	}
	return crossings
}

// assignPositions assigns a center coordinate along the cross-axis to every
// node: rows pack from zero with sep separation, then exactly ten
// alternating top-down/bottom-up relaxation sweeps drift nodes toward the
// mean of their forward neighbours while keeping order and separation
// (mermaid.rs:2527). Final centers shift the minimum left edge to zero and
// round half away from zero, clamped at zero.
func assignPositions(byRank [][]int, size []int, sep int, edges []edge, ranks []int) []int {
	n := len(size)
	parents, children := forwardAdjacency(n, edges, ranks)

	pos := make([]float64, n)
	for _, row := range byRank {
		x := 0.0
		for _, v := range row {
			half := float64(size[v]) / 2.0
			x += half
			pos[v] = x
			x += half + float64(sep)
		}
	}

	for it := 0; it < 10; it++ {
		if it%2 == 0 {
			for _, row := range byRank {
				relaxRank(row, parents, pos, size, sep)
			}
		} else {
			for ri := len(byRank) - 1; ri >= 0; ri-- {
				relaxRank(byRank[ri], children, pos, size, sep)
			}
		}
	}

	minLeft := math.Inf(1)
	for v := 0; v < n; v++ {
		minLeft = math.Min(minLeft, pos[v]-float64(size[v])/2.0)
	}
	if math.IsInf(minLeft, 0) || math.IsNaN(minLeft) {
		minLeft = 0.0
	}
	out := make([]int, n)
	for v := 0; v < n; v++ {
		out[v] = int(math.Max(math.Round(pos[v]-minLeft), 0.0))
	}
	return out
}

// relaxRank runs the three-pass row relaxation (mermaid.rs:2576): a
// left-to-right max pass, a right-to-left min pass, averaging both, then a
// final forward clamp that alone guarantees order and separation.
func relaxRank(nodes []int, neigh [][]int, pos []float64, size []int, sep int) {
	n := len(nodes)
	if n == 0 {
		return
	}
	desired := make([]float64, n)
	for i, v := range nodes {
		if len(neigh[v]) == 0 {
			desired[i] = pos[v]
		} else {
			sum := 0.0
			for _, u := range neigh[v] {
				sum += pos[u]
			}
			desired[i] = sum / float64(len(neigh[v]))
		}
	}
	half := func(i int) float64 { return float64(size[nodes[i]]) / 2.0 }
	left := make([]float64, n)
	right := make([]float64, n)
	for i := 0; i < n; i++ {
		if i == 0 {
			left[i] = desired[i]
		} else {
			left[i] = math.Max(desired[i], left[i-1]+half(i-1)+float64(sep)+half(i))
		}
	}
	for i := n - 1; i >= 0; i-- {
		if i == n-1 {
			right[i] = desired[i]
		} else {
			right[i] = math.Min(desired[i], right[i+1]-half(i+1)-float64(sep)-half(i))
		}
	}
	for i := 0; i < n; i++ {
		pos[nodes[i]] = (left[i] + right[i]) / 2.0
	}
	for i := 1; i < n; i++ {
		minP := pos[nodes[i-1]] + half(i-1) + float64(sep) + half(i)
		if pos[nodes[i]] < minP {
			pos[nodes[i]] = minP
		}
	}
}

// computeRanks assigns longest-path ranks over a cycle-broken DAG
// (mermaid.rs:2945): DFS roots are indegree-zero nodes in index order, then
// all nodes, so cycle-only components start from their lowest index; back
// edges to gray nodes are dropped; ranks relax along reverse postorder.
func computeRanks(g *graph) []int {
	n := len(g.nodes)
	children := make([][]int, n)
	indeg := make([]int, n)
	for _, e := range g.edges {
		if e.from != e.to {
			children[e.from] = append(children[e.from], e.to)
			indeg[e.to]++
		}
	}

	color := make([]uint8, n)
	dag := make([][]int, n)
	order := make([]int, 0, n)

	for start := 0; start < n; start++ {
		if indeg[start] == 0 && color[start] == 0 {
			dfsDag(start, children, color, dag, &order)
		}
	}
	for start := 0; start < n; start++ {
		if color[start] == 0 {
			dfsDag(start, children, color, dag, &order)
		}
	}

	rank := make([]int, n)
	for oi := len(order) - 1; oi >= 0; oi-- {
		u := order[oi]
		for _, v := range dag[u] {
			rank[v] = max(rank[v], rank[u]+1)
		}
	}
	return rank
}

// dfsDag is an iterative DFS with white/gray/black coloring (mermaid.rs:2976):
// edges to gray nodes are back edges and dropped (cycle break); edges to
// black nodes are kept, duplicates included; nodes append to order in
// postorder. Children visit in edge insertion order.
func dfsDag(start int, children [][]int, color []uint8, dag [][]int, order *[]int) {
	type frame struct {
		node   int
		cursor int
	}
	stack := []frame{{start, 0}}
	color[start] = 1
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		u := f.node
		if f.cursor < len(children[u]) {
			v := children[u][f.cursor]
			f.cursor++
			if color[v] == 1 {
				continue
			}
			dag[u] = append(dag[u], v)
			if color[v] == 0 {
				color[v] = 1
				stack = append(stack, frame{v, 0})
			}
		} else {
			color[u] = 2
			*order = append(*order, u)
			stack = stack[:len(stack)-1]
		}
	}
}
