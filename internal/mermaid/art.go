// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Public API: Role/Span/Line/Art types, Options, and the Render entry
// ABOUTME: point that dispatches parsers and reports failures without drawing source.
// Ports the API of crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

// Package mermaid renders a subset of Mermaid diagram source as
// deterministic Unicode box-drawing art for terminal applications.
package mermaid

import (
	"strings"
	"unicode/utf8"
)

// Role identifies the semantic class of a span; callers map roles to their
// own styling. Roles mirror the upstream per-cell classes (mermaid.rs:1388).
type Role uint8

const (
	RolePlain Role = iota
	RoleBorder
	RoleNodeText
	RoleEdge
	RoleEdgeLabel
)

// Span is a run of characters sharing one role.
type Span struct {
	Text string
	Role Role
}

// Line is one output row as role-tagged spans.
type Line []Span

// FallbackReason says why Render declined to draw the diagram.
type FallbackReason uint8

const (
	FallbackNone FallbackReason = iota
	FallbackUnsupported
	FallbackInvalid
	FallbackTooWide
	FallbackOversize
)

// Art is a rendered diagram. Concatenating each Lines entry's span texts
// equals the corresponding PlainLines entry. DiagramType is the recognized
// diagram family on success.
type Art struct {
	canvasWidth    int
	Lines          []Line
	PlainLines     []string
	DiagramType    string
	FallbackReason FallbackReason
	RequiredWidth  int // Minimum canvas width on FallbackTooWide.
}

// Options controls rendering.
type Options struct {
	// MaxWidth is the terminal display-column limit. A value <= 0 is unbounded.
	MaxWidth int
	// TryAlternate retries graphs on the other axis only if the authored layout is too wide.
	TryAlternate bool
	// RejectCombiningMarks declines graph labels with zero-width combining marks.
	RejectCombiningMarks bool
	// LineWidth optionally checks the final rows with the caller's terminal metrics.
	LineWidth func(string) int
}

// A terminal may count more columns than the canvas. In that case even a
// rejected layout needs its rows measured to give a usable resize hint.
func (o Options) layoutLimit() int {
	if o.LineWidth != nil {
		return 0
	}
	return o.MaxWidth
}

func (o Options) checkRows(art Art) int {
	if o.LineWidth == nil || o.MaxWidth <= 0 {
		return 0
	}
	required := art.canvasWidth
	for _, line := range art.PlainLines {
		required = max(required, o.LineWidth(line))
	}
	if required > o.MaxWidth {
		return required
	}
	return 0
}

// Render returns no lines and ok=false when the caller should keep the source.
func Render(source string, options Options) (Art, bool) {
	if strings.TrimSpace(source) == "" {
		return Art{}, false
	}
	// Upstream operates on Rust &str, which is valid UTF-8 by construction;
	// Go strings are not. Invalid byte sequences are replaced with U+FFFD so
	// output is always valid UTF-8 (see PORTING.md); valid sources pass
	// through byte-exact.
	if !utf8.ValidString(source) {
		source = strings.ToValidUTF8(source, "�")
	}
	statements := splitSource(source)
	for _, parse := range diagramParsers {
		art, reason, matched := parse(statements, options)
		if !matched {
			continue
		}
		if reason == FallbackNone {
			return art, true
		}
		return Art{FallbackReason: reason, RequiredWidth: art.RequiredWidth}, false
	}
	return Art{FallbackReason: FallbackUnsupported}, false
}

// diagramParsers is the dispatch chain in upstream order (mermaid.rs:70-85):
// graph/flowchart, stateDiagram, classDiagram, erDiagram, sequenceDiagram.
// A parser reports matched=false when the source is not its diagram family,
// letting the next parser try. A matched parser returns rendered art with
// FallbackNone, or a reason (FallbackInvalid, FallbackTooWide,
// FallbackOversize) that leaves the source to the caller.
var diagramParsers = []func(statements sourceStatements, options Options) (Art, FallbackReason, bool){
	renderFlowchart,
	renderState,
	renderClassDiagram,
	renderERDiagram,
	renderSequence,
}
