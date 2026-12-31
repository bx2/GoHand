// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Flowchart graph model shared by the diagram parsers: node, edge,
// ABOUTME: group, and direction types plus insertion-ordered node registration.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import "unicode"

// shape selects a node's box glyph set (mermaid.rs:95). Diamond has no
// diamond geometry: it draws with rounded corners exactly like Round
// (mermaid.rs:2716).
type shape uint8

const (
	shapeRect shape = iota
	shapeRound
	shapeDiamond
)

// node is one diagram node (mermaid.rs:102).
type node struct {
	label string
	shape shape
}

// head decorates an edge end (mermaid.rs:107).
type head uint8

const (
	headNone head = iota
	headArrow
	headCircle
	headCross
	headTriangle
	headDiamondFill
	headDiamondOpen
)

// lineKind is an edge line style (mermaid.rs:118).
type lineKind uint8

const (
	lineSolid lineKind = iota
	lineDotted
	lineThick
)

// edge connects two nodes by index. An empty label means unlabeled: every
// upstream label sink filters through non_empty (mermaid.rs:733), so
// Option<String> never holds an empty string.
type edge struct {
	shared   *sharedLabel
	from     int
	to       int
	label    string
	headTo   head
	headFrom head
	line     lineKind
}

type sharedLabel struct {
	width int
	text  string
}

func (e *edge) labelWidth() int {
	if e.shared != nil {
		return e.shared.width
	}
	return stringWidth(e.label)
}

func (e *edge) fittedLabel() string {
	if e.shared != nil {
		return e.shared.text
	}
	return fitLabel(e.label, maxLabel)
}

// dir is the graph flow direction (mermaid.rs:134).
type dir uint8

const (
	dirDown dir = iota
	dirUp
	dirRight
	dirLeft
)

// group is a subgraph frame; parent is a group index or -1 for top level
// (mermaid.rs:142).
type group struct {
	id     string
	label  string
	parent int
}

// graph is a parsed diagram (mermaid.rs:148). Node, edge, and group order is
// insertion order and drives all layout; index is lookup-only so map
// iteration never reaches output. nodeGroup parallels nodes and holds each
// node's group at creation time (-1 = none).
type graph struct {
	nodes     []node
	edges     []edge
	index     map[string]int
	groups    []group
	nodeGroup []int
	curGroup  int
	overCap   bool
	dir       dir
}

func newGraph(d dir) *graph {
	return &graph{index: make(map[string]int), curGroup: -1, dir: d}
}

// The canvas stores one rune per cell, so a nonspacing accent advances
// the pen despite contributing no width to the measured label. Variation
// selectors can instead widen the preceding glyph to fill both cells.
func hasCombiningMarks(label string) bool {
	for _, r := range label {
		if unicode.IsMark(r) && charWidth(r) == 0 && !unicode.Is(unicode.Variation_Selector, r) {
			return true
		}
	}
	return false
}

func (g *graph) hasCombiningMarks() bool {
	for _, n := range g.nodes {
		if hasCombiningMarks(n.label) {
			return true
		}
	}
	for _, gr := range g.groups {
		if hasCombiningMarks(gr.label) {
			return true
		}
	}
	for i, e := range g.edges {
		// A fan-out stores consecutive edges with a single shared label.
		if e.shared != nil && i > 0 && e.shared == g.edges[i-1].shared {
			continue
		}
		if hasCombiningMarks(e.label) {
			return true
		}
	}
	return false
}

// nodeIndex returns the index for id, registering a new node when unknown
// (mermaid.rs:160). A non-nil label overwrites both label and shape of an
// existing node; nodeGroup is never updated, so a node keeps the group it
// was first created in. Exceeding maxNodes sets overCap and reports ok=false.
func (g *graph) nodeIndex(id string, label *string, sh shape) (int, bool) {
	if i, ok := g.index[id]; ok {
		if label != nil {
			g.nodes[i].label = *label
			g.nodes[i].shape = sh
		}
		return i, true
	}
	if len(g.nodes) >= maxNodes {
		g.overCap = true
		return 0, false
	}
	l := id
	if label != nil {
		l = *label
	}
	g.index[id] = len(g.nodes)
	g.nodes = append(g.nodes, node{label: l, shape: sh})
	g.nodeGroup = append(g.nodeGroup, g.curGroup)
	return len(g.nodes) - 1, true
}

// nodeLabel overwrites only the label of an existing node (shape untouched),
// or registers a new Round node (mermaid.rs:179).
func (g *graph) nodeLabel(id, label string) (int, bool) {
	if i, ok := g.index[id]; ok {
		g.nodes[i].label = label
		return i, true
	}
	return g.nodeIndex(id, &label, shapeRound)
}
