package cli

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	gfm "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"
)

// Only the active reply has a streaming cache. Its prefix ends at a top-level
// block boundary; the rest of the document can still change with each delta.
type markdownStream struct {
	pos     int
	source  string
	head    renderedReply
	pending string
	table   tablePreview
	code    codePreview
}

func (m *markdownCache) streaming(pos int, source string, width int) renderedReply {
	m.prepare(width)
	s := &m.stream
	if s.pos != pos || !strings.HasPrefix(source, s.source) {
		*s = markdownStream{pos: pos}
	}
	s.source = source
	body := source
	if tail, ok := strings.CutPrefix(source, s.head.source); ok {
		// The prefix is already sanitized. Only scan new or unfinished blocks.
		if clean := text(tail); clean != tail {
			body = s.head.source + clean
		}
	} else {
		// Filtering controls or expanding tabs changed the original offsets.
		body = text(source)
		if !strings.HasPrefix(body, s.head.source) {
			*s = markdownStream{pos: pos, source: source}
		}
	}
	if s.table.header != "" && m.extendTable(body) {
		return s.table.renderedReply
	}
	tail := body[len(s.head.source):]
	src := []byte(tail)
	ctx := parser.NewContext()
	doc := m.renderer.parser.Parse(gmtext.NewReader(src), parser.WithContext(ctx))
	hasRefs := len(ctx.References()) != 0
	if hasRefs {
		// A later definition can resolve links anywhere, including in the head.
		if s.head.source != "" {
			*s = markdownStream{pos: pos}
			return m.render(body)
		}
	} else if next, start := streamBoundary(doc, tail); next != nil {
		settled := ast.NewDocument()
		for doc.FirstChild() != next {
			settled.AppendChild(settled, doc.FirstChild())
		}
		head, err := m.appendBlocks(src, settled, true)
		if err != nil {
			return m.streamFallback(body)
		}
		head.source = body[:len(s.head.source)+start]
		s.head = head
		s.code = codePreview{}
		s.table = tablePreview{}
	}
	// Row widths are computed over the whole table. Don't resize it for every
	// character in the unfinished row, or rebuild the same grid each frame.
	held := incompleteRow(doc, tail)
	if held != nil {
		body = body[:len(body)-len(tail)+held.Pos()]
		if s.table.source == body {
			return s.table.renderedReply
		}
		src = src[:held.Pos()]
		held.Parent().RemoveChild(held.Parent(), held)
	} else if closer := previewCloser(doc, tail); closer != "" {
		// Synthetic closers are display-only: never cache or commit them.
		src = []byte(body[len(s.head.source):] + closer)
		doc = m.renderer.parser.Parse(gmtext.NewReader(src))
	}
	s.table = tablePreview{}
	reply, err := m.liveBlocks(src, doc)
	if err != nil {
		return m.streamFallback(body)
	}
	// The timeline copies these rows and selection runs. Reuse the space
	// following the immutable prefix on the next frame.
	s.head.rows = reply.rows[:len(s.head.rows)]
	s.head.runs = reply.runs[:len(s.head.runs)]
	reply = reply.trimmed()
	if hasRefs {
		s.table.header = ""
	}
	if held != nil || s.table.header != "" {
		reply.source = body
		s.table.renderedReply = reply
	}
	return reply
}

var unfinishedLink = regexp.MustCompile(`(?:^|[^!\\])\[[^\[\]\n]+\]\([^()\s]+$`)

// Only repair contiguous literal text at the end of prose. In particular,
// never interpret punctuation in an open fence or a completed code span.
func previewCloser(doc ast.Node, source string) string {
	n := doc
	for n.LastChild() != nil {
		n = n.LastChild()
	}
	if n.Kind() != ast.KindText && n.Kind() != ast.KindAutoLink {
		return ""
	}
	switch n.Parent().Kind() {
	case ast.KindParagraph, ast.KindHeading, ast.KindTextBlock:
	default:
		return ""
	}
	// GFM may already have turned the unfinished destination into an autolink.
	line := source[strings.LastIndexByte(source, '\n')+1:]
	if strings.Contains(line, "](") && unfinishedLink.MatchString(line) {
		return ")"
	}
	last, ok := n.(*ast.Text)
	if !ok || last.Segment.Stop != len(source) {
		return ""
	}
	start := last.Segment.Start
	for prev := last.PreviousSibling(); prev != nil; prev = prev.PreviousSibling() {
		t, ok := prev.(*ast.Text)
		if !ok || t.Segment.Stop != start {
			break
		}
		start = t.Segment.Start
	}
	literal := source[start:]
	for _, mark := range []string{"`", "**"} {
		i := strings.LastIndex(literal, mark)
		if i < 0 || i > 0 && !strings.ContainsRune(" (", rune(literal[i-1])) {
			continue
		}
		if rest := literal[i+len(mark):]; rest != "" && rest[0] != ' ' && !strings.ContainsAny(rest, "`*\n") {
			return mark
		}
	}
	return ""
}

func incompleteRow(doc ast.Node, source string) ast.Node {
	table, ok := doc.LastChild().(*gfm.Table)
	if !ok || strings.HasSuffix(source, "\n") {
		return nil
	}
	row := table.LastChild()
	if row.Kind() != gfm.KindTableRow || row.Pos() < 0 {
		return nil
	}
	line := strings.TrimSpace(source[row.Pos():])
	if row.LastChild().Pos() >= 0 && strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		return nil
	}
	return row
}

type tablePreview struct {
	renderedReply
	header string
}

// A pipe-led continuation can't interrupt the table or define references.
// Let Goldmark parse just those lines with the previous column widths.
func (m *markdownCache) extendTable(body string) bool {
	p := &m.stream.table
	delta, ok := strings.CutPrefix(body, p.source)
	if !ok {
		return false
	}
	if !strings.HasSuffix(p.source, "\n") {
		// A closing pipe can still be followed by more cells on this line.
		if delta, ok = strings.CutPrefix(delta, "\n"); !ok {
			return false
		}
	}
	for line := range strings.Lines(delta) {
		if !strings.HasPrefix(line, "|") {
			return false
		}
	}
	part := p.header + delta
	src := []byte(part)
	doc := m.renderer.parser.Parse(gmtext.NewReader(src))
	t, ok := doc.FirstChild().(*gfm.Table)
	if !ok || t.NextSibling() != nil {
		return false
	}
	if held := incompleteRow(doc, part); held != nil {
		body = body[:len(body)-len(part)+held.Pos()]
		src = src[:held.Pos()]
		t.RemoveChild(t, held)
	}
	if t.FirstChild() != t.LastChild() {
		out, grids, err := m.renderer.render(src, doc)
		if err != nil {
			return false
		}
		extra, header := m.tableRows(renderedReply{}, t, src, out, grids)
		if header != p.header {
			return false
		}
		// Replace the bottom border with the separator and new rows. Omit
		// the temporary top border and header from both display and selection.
		extra = extra.trimmed()
		bottom := len(p.rows) - 1
		p.rows = append(p.rows[:bottom], extra.rows[2:]...)
		p.runs.appendAt(extra.runs[extra.runs.from(2):], bottom-2, 0)
	}
	p.source = body
	return true
}

// Links are resolved across the document. Only reuse a standalone grid
// whose selection metadata matched every line, including the bottom border.
func (m *markdownCache) tableRows(head renderedReply, t *gfm.Table, src []byte, out string, grids []*tableText) (renderedReply, string) {
	var header string
	if len(grids) == 1 && len(m.renderer.links) == 0 {
		header = grids[0].previewHeader(t, src)
	}
	reply := m.appendRows(head, out, grids)
	if len(grids) == 1 && len(grids[0].lines) != 0 {
		header = ""
	}
	return reply, header
}

// Use Goldmark's block positions, not blank lines inside lists or fences. The
// last line can still turn into a list continuation ("2" → "2.") or stop
// interrupting a paragraph ("#" → "#tag"). Wait for a definite separation.
func streamBoundary(doc ast.Node, source string) (ast.Node, int) {
	for next := doc.LastChild(); next != nil; next = next.PreviousSibling() {
		prev := next.PreviousSibling()
		if prev == nil || next.Pos() < 0 {
			continue
		}
		start := strings.LastIndexByte(source[:next.Pos()], '\n') + 1
		if start <= prev.Pos() || start == 0 {
			continue
		}
		switch prev.Kind() {
		case gfm.KindDefinitionList, ast.KindHTMLBlock:
			// A following term may join a definition list. HTML can end mid-row.
			continue
		case ast.KindHeading, ast.KindThematicBreak, ast.KindFencedCodeBlock:
			return next, start
		}
		if !strings.Contains(source[start:], "\n") {
			if prev.Kind() == ast.KindList || !strings.HasSuffix(source[:start], "\n\n") || source[start:] == ":" {
				continue
			}
		}
		return next, start
	}
	return nil, 0
}

func (m *markdownCache) appendBlocks(src []byte, doc ast.Node, settle bool) (renderedReply, error) {
	s := &m.stream
	var table *gfm.Table
	if !settle && doc.FirstChild() == doc.LastChild() {
		table, _ = doc.FirstChild().(*gfm.Table)
	}
	if s.head.source != "" && doc.FirstChild() != nil {
		// Glamour omits the leading separator on a document's first paragraph
		// or heading. Keep the sibling relationship without drawing the head.
		doc.InsertBefore(doc, doc.FirstChild(), ast.NewTextBlock())
	}
	out, grids, err := m.renderer.render(src, doc)
	if err != nil {
		return renderedReply{}, err
	}
	// Glamour can leave a quote marker or color reset on the same logical
	// line as the next block. Only commit newline-terminated rows.
	out = s.pending + out
	if settle {
		end := strings.LastIndexByte(out, '\n') + 1
		s.pending, out = out[end:], out[:end]
	} else if table != nil {
		var reply renderedReply
		reply, s.table.header = m.tableRows(s.head, table, src, out, grids)
		return reply, nil
	}
	return m.appendRows(s.head, out, grids), nil
}

func (m *markdownCache) streamFallback(body string) renderedReply {
	m.stream = markdownStream{}
	m.renderer = nil
	return m.appendRows(renderedReply{}, body, nil).trimmed()
}

// Chroma doesn't expose a resumable lexer. Keep a few lines of overlap and
// check their highlighting before reusing earlier lines. If the context has
// changed (e.g. inside a multiline comment), highlight the entire block.
type codePreview struct {
	from  int
	check string
	head  renderedReply
}

func (m *markdownCache) liveBlocks(src []byte, doc ast.Node) (renderedReply, error) {
	s := &m.stream
	prev := s.code
	s.code = codePreview{}
	block, ok := doc.FirstChild().(*ast.FencedCodeBlock)
	const overlap = 4
	if !ok || block.NextSibling() != nil || block.Lines().Len() <= overlap || len(block.Language(src)) == 0 {
		return m.appendBlocks(src, doc, false)
	}
	lines := *block.Lines()
	n := lines.Len()
	if lines.At(n-1).Stop < len(src) {
		// The closing fence has arrived. Draw with full lexer context.
		return m.appendBlocks(src, doc, false)
	}
	head := s.head
	var out string
	if prev.from > 0 && prev.from < n {
		block.Lines().SetSliced(prev.from, n)
		part, _, err := m.renderer.render(src, doc)
		block.SetLines(&lines)
		if err != nil {
			return renderedReply{}, err
		}
		// Only the first window needs Glamour's leading blank line.
		if part, ok := strings.CutPrefix(part, "\n"); ok && strings.HasPrefix(part, prev.check) {
			head, out = prev.head, part
		}
	}
	if out == "" {
		var err error
		out, _, err = m.renderer.render(src, doc)
		if err != nil {
			return renderedReply{}, err
		}
		out = s.pending + out
	}
	// Some lexers recognize a multiline token only when it closes, so a
	// matching overlap alone isn't enough if its opener would be left out.
	prefix := src[lines.At(0).Start:lines.At(n-overlap).Start]
	if bytes.Count(prefix, []byte("/*")) != bytes.Count(prefix, []byte("*/")) ||
		bytes.Count(prefix, []byte("`"))%2 != 0 || bytes.Count(prefix, []byte(`"""`))%2 != 0 ||
		bytes.Count(prefix, []byte("'''"))%2 != 0 {
		return m.appendRows(head, out, nil), nil
	}
	// Fenced code has one newline per source line, even at EOF. Cache the
	// finished rows before wrapping, so soft wraps never affect offsets.
	// A reset sequence may follow the last newline of a colored comment.
	cut := strings.LastIndexByte(out, '\n') + 1
	for range overlap {
		if cut == 0 {
			return m.appendRows(head, out, nil), nil
		}
		cut = strings.LastIndexByte(out[:cut-1], '\n') + 1
	}
	head = m.appendRows(head, out[:cut], nil)
	first, rest, _ := strings.Cut(out[cut:], "\n")
	second, _, _ := strings.Cut(rest, "\n")
	s.code = codePreview{from: n - overlap, check: first + "\n" + second + "\n", head: head}
	return m.appendRows(head, out[cut:], nil), nil
}
