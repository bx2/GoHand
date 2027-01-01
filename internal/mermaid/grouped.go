// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Grouped (subgraph) rendering: edge scoping across nested groups,
// ABOUTME: recursive per-scope layout, and titled frames around sub-canvases.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import "strings"

// item identifies a node or group inside a render scope (mermaid.rs:1936).
type item struct {
	group bool
	idx   int
}

// scopedEdge is an original edge re-anchored to the items visible in one
// scope; edge keeps the index into graph.edges for label and head lookup.
type scopedEdge struct {
	from item
	to   item
	edge int
}

// renderGrouped renders a graph with subgraphs (mermaid.rs:1942): group-id
// nodes become frame proxies, every edge is lifted to the deepest scope the
// endpoints share, empty groups are dropped, and the root scope lays out
// with nested groups as pre-rendered frames.
func renderGrouped(g *graph, maxWidth int) (Art, oversize) {
	proxy := make(map[int]int)
	for gi, gr := range g.groups {
		if ni, ok := g.index[gr.id]; ok {
			proxy[ni] = gi
		}
	}

	// groupChain walks parent links to a root-first chain; -1 means no group.
	groupChain := func(gi int) []int {
		var chain []int
		for cur := gi; cur >= 0; cur = g.groups[cur].parent {
			chain = append(chain, cur)
		}
		for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
			chain[i], chain[j] = chain[j], chain[i]
		}
		return chain
	}
	endpoint := func(n int) (item, []int) {
		if gi, ok := proxy[n]; ok {
			return item{group: true, idx: gi}, groupChain(g.groups[gi].parent)
		}
		return item{group: false, idx: n}, groupChain(g.nodeGroup[n])
	}

	// Scope keys are group indices with -1 for the root scope.
	scopeEdges := make(map[int][]scopedEdge)
	referenced := make([]bool, len(g.groups))
	for ei, e := range g.edges {
		itemF, chainF := endpoint(e.from)
		itemT, chainT := endpoint(e.to)
		k := 0
		for k < len(chainF) && k < len(chainT) && chainF[k] == chainT[k] {
			k++
		}
		scope := -1
		if k > 0 {
			scope = chainF[k-1]
		}
		f := itemF
		if len(chainF) > k {
			f = item{group: true, idx: chainF[k]}
		}
		t := itemT
		if len(chainT) > k {
			t = item{group: true, idx: chainT[k]}
		}
		if f.group {
			referenced[f.idx] = true
		}
		if t.group {
			referenced[t.idx] = true
		}
		scopeEdges[scope] = append(scopeEdges[scope], scopedEdge{from: f, to: t, edge: ei})
	}

	directNodes := make(map[int][]int)
	for ni, gi := range g.nodeGroup {
		if _, isProxy := proxy[ni]; !isProxy {
			directNodes[gi] = append(directNodes[gi], ni)
		}
	}
	// The reverse-index sweep relies on children having higher indices than
	// their parents (the parser's creation order).
	keep := make([]bool, len(g.groups))
	for gi := len(g.groups) - 1; gi >= 0; gi-- {
		hasNodes := len(directNodes[gi]) > 0
		hasChildren := false
		for ci := range g.groups {
			if g.groups[ci].parent == gi && keep[ci] {
				hasChildren = true
				break
			}
		}
		keep[gi] = hasNodes || hasChildren || referenced[gi]
	}

	c, ov := buildScope(g, -1, scopeEdges, directNodes, keep, maxWidth)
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

// buildScope lays out one scope's direct nodes plus its kept child groups as
// a synthesized graph (mermaid.rs:2028). Child groups recurse with no width
// cap: only the outermost canvas enforces maxWidth, while every nested
// layoutCanvas still enforces maxCanvasCells.
func buildScope(g *graph, scope int, scopeEdges map[int][]scopedEdge, directNodes map[int][]int, keep []bool, maxWidth int) (*canvas, oversize) {
	var items []item
	for _, ni := range directNodes[scope] {
		items = append(items, item{group: false, idx: ni})
	}
	for gi := range g.groups {
		if g.groups[gi].parent == scope && keep[gi] {
			items = append(items, item{group: true, idx: gi})
		}
	}

	if len(items) == 0 {
		return newCanvas(1, 1), oversize{}
	}

	indexOf := make(map[item]int)
	var nodes []node
	var extras []nodeExtra
	for _, it := range items {
		indexOf[it] = len(nodes)
		if it.group {
			sub, ov := buildScope(g, it.idx, scopeEdges, directNodes, keep, 0)
			if ov.reason != FallbackNone {
				return nil, ov
			}
			nodes = append(nodes, node{label: g.groups[it.idx].label, shape: shapeRect})
			extras = append(extras, nodeExtra{frame: sub})
		} else {
			nodes = append(nodes, node{label: g.nodes[it.idx].label, shape: g.nodes[it.idx].shape})
			extras = append(extras, nodeExtra{})
		}
	}

	var edges []edge
	for _, se := range scopeEdges[scope] {
		fi, okF := indexOf[se.from]
		ti, okT := indexOf[se.to]
		if !okF || !okT {
			continue
		}
		e := g.edges[se.edge]
		e.from, e.to = fi, ti
		edges = append(edges, e)
	}

	synth := newGraph(g.dir)
	synth.nodes = nodes
	synth.edges = edges
	return layoutCanvas(synth, extras, maxWidth)
}

// drawFrame draws a rectangular frame with the fitted title embedded in the
// top border and the sub-canvas blitted centered inside (mermaid.rs:2135).
func drawFrame(c *canvas, p *placed, title string, sub *canvas) {
	drawBox(c, p, nil, shapeRect)
	t := fitLabel(title, satSub(p.w, 4))
	drawSeqText(c, " "+t+" ", p.x+1, p.y, clsText)
	ox := p.x + 1 + (p.w-2-sub.w)/2
	oy := p.y + 1 + (p.h-2-sub.h)/2
	c.blit(sub, ox, oy)
}

// drawSeqText writes text with CONT continuation cells for wide glyphs,
// zeroing the mask under every written cell so finalizeMask cannot redraw
// border glyphs over it (mermaid.rs:3488).
func drawSeqText(c *canvas, text string, x, y int, cl cls) {
	cur := x
	for _, ch := range text {
		cw := max(charWidth(ch), 1)
		for k := 0; k < cw; k++ {
			if cur+k >= 0 && cur+k < c.w && y >= 0 && y < c.h {
				c.mask[c.idx(cur+k, y)] = 0
			}
			if k == 0 {
				c.set(cur+k, y, ch, cl)
			} else {
				c.set(cur+k, y, cont, cl)
			}
		}
		cur += cw
	}
}

// A frame can hide the distinction between different members' connections.
// Only flat groups with real node endpoints can be listed by member ID.
func collapsedMembers(g *graph) bool {
	for _, gr := range g.groups {
		if _, proxy := g.index[gr.id]; proxy || gr.parent >= 0 {
			return false
		}
	}
	endpoint := func(i int) item {
		if gi := g.nodeGroup[i]; gi >= 0 {
			return item{group: true, idx: gi}
		}
		return item{idx: i}
	}
	seen := make(map[[2]item][2]int)
	for _, e := range g.edges {
		pair := [2]item{endpoint(e.from), endpoint(e.to)}
		if pair[0] == pair[1] {
			continue
		}
		members := [2]int{e.from, e.to}
		if prev, ok := seen[pair]; ok && prev != members {
			return true
		}
		seen[pair] = members
	}
	return false
}

// When frame routing cannot separate the labels, draw outgoing edges under
// each source. Destination IDs distinguish even nodes with identical labels.
func layoutMembers(g *graph, maxWidth int) (Art, oversize) {
	ids := make([]string, len(g.nodes))
	idWidths := make([]int, len(g.nodes))
	for id, i := range g.index {
		ids[i] = id
		idWidths[i] = labelCells(id)
	}
	out := make([][]int, len(g.nodes))
	for i, e := range g.edges {
		out[e.from] = append(out[e.from], i)
	}
	w, h := 0, len(g.nodes)+len(g.edges)
	members := make([][]int, len(g.groups)+1)
	labels := make([][]string, len(g.nodes))
	for i, n := range g.nodes {
		gi := g.nodeGroup[i]
		if gi < 0 {
			gi = len(g.groups)
		}
		if len(members[gi]) == 0 && gi < len(g.groups) {
			h += 2
			w = max(w, 4+labelCells(g.groups[gi].label))
		}
		members[gi] = append(members[gi], i)
		labels[i] = strings.Split(n.label, `\n`)
		h += len(labels[i]) - 1
		width := idWidths[i]
		if ids[i] != n.label {
			width += 2 + labelCells(labels[i][0])
		}
		w = max(w, 4+width)
		for _, line := range labels[i][1:] {
			w = max(w, 6+labelCells(line))
		}
	}
	for i := range g.edges {
		e := &g.edges[i]
		width := 10 + idWidths[e.to]
		if e.label != "" {
			width += 2 + labelCells(e.fittedLabel())
		}
		w = max(w, width)
	}
	if w > maxCanvasCells/h {
		return Art{}, oversize{reason: FallbackOversize}
	}
	if maxWidth > 0 && w > maxWidth {
		return Art{}, oversize{reason: FallbackTooWide, width: w}
	}
	c := newCanvas(w, h)
	y := 0
	for gi, ns := range members {
		if len(ns) == 0 {
			continue
		}
		framed := gi < len(g.groups)
		if framed {
			height := 2
			for _, i := range ns {
				height += len(labels[i]) + len(out[i])
			}
			drawBox(c, &placed{y: y, w: w, h: height}, nil, shapeRect)
			drawSeqText(c, " "+g.groups[gi].label+" ", 1, y, clsText)
			y++
		}
		for _, i := range ns {
			text := ids[i]
			if text != g.nodes[i].label {
				text += ": " + labels[i][0]
			}
			drawSeqText(c, text, 2, y, clsText)
			y++
			for _, line := range labels[i][1:] {
				drawSeqText(c, line, 4, y, clsText)
				y++
			}
			for _, j := range out[i] {
				e := &g.edges[j]
				line := '─'
				if e.line == lineDotted {
					line = '╌'
				} else if e.line == lineThick {
					line = '━'
				}
				wire := []rune{line, line, line}
				if e.headFrom != headNone {
					wire[0] = headGlyph(e.headFrom, '◄')
				}
				if e.headTo != headNone {
					wire[2] = headGlyph(e.headTo, '▶')
				}
				drawSeqText(c, string(wire), 4, y, clsEdge)
				drawSeqText(c, ids[e.to], 8, y, clsText)
				if e.label != "" {
					drawSeqText(c, e.fittedLabel(), 10+idWidths[e.to], y, clsEdgeLabel)
				}
				y++
			}
		}
		if framed {
			y++
		}
	}
	c.finalizeMask()
	return canvasArt(c), oversize{}
}
