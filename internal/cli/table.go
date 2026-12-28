package cli

import (
	"bytes"
	"fmt"
	"html"
	"strings"

	md "charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gfm "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Lay out tables and Mermaid diagrams at the available terminal width before
// passing the rest of the document to Glamour's ANSI renderer.
type replyRenderer struct {
	parser  parser.Parser
	blocks  renderer.Renderer
	inline  *md.ANSIRenderer
	ctx     md.RenderContext
	width   int
	border  lipgloss.Style
	dir     string
	links   map[string]string
	native  map[string]string
	mermaid mermaidCache
}

func newReplyRenderer(width int, styles *md.StyleConfig) *replyRenderer {
	markdown := goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithBlockParsers(
			util.Prioritized(replyFenceParser{parser.NewFencedCodeBlockParser()}, 699))))
	// Keep logical lines intact until the last layout step, so the clipboard
	// can distinguish terminal wraps from newlines in code and lists.
	opts := md.Options{Styles: *styles, InlineTableLinks: true}
	ar := md.NewRenderer(opts)
	r := &replyRenderer{
		parser: markdown.Parser(),
		blocks: renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(ar, 1000))),
		inline: ar,
		ctx:    md.NewRenderContext(opts),
		width:  width,
	}
	if color := styles.HorizontalRule.Color; color != nil {
		r.border = lipgloss.NewStyle().Foreground(lipgloss.Color(*color))
	}
	return r
}

func (r *replyRenderer) render(src []byte, doc ast.Node) (string, []*tableText, error) {
	var grids []*tableText
	var blocks []ast.Node
	r.links, r.native = nil, nil
	allowLinks := !bytes.Contains(src, []byte("&#")) || !strings.Contains(html.UnescapeString(string(src)), "\x1b")
	if bytes.ContainsAny(src, "|[:`~") || bytes.Contains(src, []byte("www.")) {
		_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			var href []byte
			switch node := n.(type) {
			case *gfm.Table:
				blocks = append(blocks, node)
			case *ast.FencedCodeBlock:
				if _, closed := node.AttributeString("mermaid"); closed {
					blocks = append(blocks, node)
				}
			case *ast.Link:
				href = node.Destination
			case *ast.Image:
				href = node.Destination
			case *ast.AutoLink:
				href = node.URL(src)
			}
			if allowLinks && len(href) > 0 {
				r.addLink(string(util.UnescapePunctuations(href)))
			}
			return ast.WalkContinue, nil
		})
	}
	for _, block := range blocks {
		var grid string
		switch b := block.(type) {
		case *gfm.Table:
			var layout *tableText
			var err error
			grid, layout, err = r.grid(b, src)
			if err != nil {
				return "", nil, err
			}
			if layout != nil {
				grids = append(grids, layout)
				// Reserve selection metadata for actual table rows, not lookalike
				// borders in diagrams or code. text() strips NUL from the input.
				grid = "\x00" + strings.ReplaceAll(grid, "\n", "\n\x00")
			}
		case *ast.FencedCodeBlock:
			width := r.blockWidth(b)
			var required int
			grid, required = r.mermaid.render(b, src, width)
			if required > 0 {
				notice := fmt.Sprintf("Diagram too wide (%d columns required, %d available)", required, width)
				start := len(src)
				src = append(src, r.border.Render(notice)+"\n"...)
				b.Parent().InsertAfter(b.Parent(), b, ast.NewTextSegment(gmtext.NewSegment(start, len(src))))
			}
			if grid == "" {
				continue
			}
		}
		// Glamour decodes entities and backslash escapes in text nodes. The
		// rendered grids are already terminal text, so keep them literal.
		start := len(src)
		src = append(src, '\n')
		src = append(src, literalGrid.Replace(grid)...)
		src = append(src, '\n')
		parent := block.Parent()
		parent.ReplaceChild(parent, block, ast.NewTextSegment(gmtext.NewSegment(start, len(src))))
	}
	var out strings.Builder
	out.Grow(len(src))
	err := r.blocks.Render(&out, src, doc)
	return out.String(), grids, err
}

var literalGrid = strings.NewReplacer(`\`, `\\`, "&", "&amp;")

func (r *replyRenderer) blockWidth(block ast.Node) int {
	width := r.width
	for p := block.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case ast.KindBlockquote, ast.KindListItem:
			width -= 2
		}
	}
	return max(1, width)
}

func (r *replyRenderer) grid(t *gfm.Table, src []byte) (string, *tableText, error) {
	width := r.blockWidth(t)
	var rows [][]string
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		cells := make([]string, 0, len(t.Alignments))
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			value, err := r.cell(cell, src)
			if err != nil {
				return "", nil, err
			}
			cells = append(cells, value)
		}
		rows = append(rows, cells)
	}
	cellStyle := lipgloss.NewStyle().Padding(0, 1)
	grid := table.New().FitContent().BorderRow(true).BorderStyle(r.border).
		StyleFunc(func(row, col int) lipgloss.Style {
			if row == table.HeaderRow {
				return cellStyle.Bold(true).Align(lipgloss.Center)
			}
			switch t.Alignments[col] {
			case gfm.AlignCenter:
				return cellStyle.Align(lipgloss.Center)
			case gfm.AlignRight:
				return cellStyle.Align(lipgloss.Right)
			}
			return cellStyle
		})
	grid.Headers(rows[0]...).Rows(rows[1:]...)
	borderWidth := len(t.Alignments) + 1
	// Leave room for each column's border, padding and a wide character.
	// Below that minimum, show the fields vertically rather than losing cells.
	for _, w := range []int{width, width - borderWidth} {
		if w < 1+5*len(t.Alignments) {
			break
		}
		rendered := grid.Width(w).String()
		g := &tableText{lines: strings.Split(ansi.Strip(rendered), "\n"), cells: rows, first: true}
		for i, ch := range []rune(g.lines[0]) {
			if ch != '─' {
				g.columns = append(g.columns, i)
			}
		}
		if len(g.columns) == borderWidth {
			return rendered, g, nil
		}
	}
	return stackedTable(rows, width), nil, nil
}

func stackedTable(rows [][]string, width int) string {
	var lines []string
	add := func(s string) { lines = append(lines, lipgloss.Wrap(s, width, "")) }
	for _, row := range rows[1:] {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		for i, value := range row {
			label := rows[0][i]
			if lipgloss.Width(label) >= width {
				add(bold + label + reset)
				add(value)
			} else {
				add(label + ": " + value)
			}
		}
	}
	if len(lines) == 0 {
		lines = rows[0]
	}
	return strings.Join(lines, "\n")
}

func (r *replyRenderer) cell(cell ast.Node, src []byte) (string, error) {
	var content strings.Builder
	for child := cell.FirstChild(); child != nil; child = child.NextSibling() {
		if element := r.inline.NewElement(child, src).Renderer; element != nil {
			if err := element.Render(&content, r.ctx); err != nil {
				return "", err
			}
		}
	}
	return r.markdownLine(content.String()), nil
}

// Track the rows generated by the table renderer, not arbitrary box-drawing
// characters in code or prose. The top border gives the column positions,
// including when a cell contains a literal │ or a wide character.
type tableText struct {
	lines   []string
	cells   [][]string
	columns []int
	first   bool
}

// Use placeholder cells at the natural column widths and the original GFM
// alignment line. Squeezed columns depend on the distribution of all rows.
// Build this before consume advances through the lines and cells.
func (g *tableText) previewHeader(t *gfm.Table, src []byte) string {
	// Without a leading pipe, a later row could complete a multiline
	// reference definition that started in the header instead.
	if pos := t.FirstChild().Pos(); pos < 0 || pos >= len(src) || src[pos] != '|' {
		return ""
	}
	first := t.FirstChild().NextSibling()
	if first == nil || first.Pos() <= 0 || src[first.Pos()-1] != '\n' || bytes.Contains(src, []byte("&#")) {
		return ""
	}
	// A blank line after the last row has already ended the table.
	if bytes.ContainsRune(bytes.TrimSuffix(src[t.LastChild().Pos():], []byte("\n")), '\n') {
		return ""
	}
	var b strings.Builder
	for col, end := range g.columns[1:] {
		width := end - g.columns[col] - 3 // one border and two spaces
		for _, row := range g.cells {
			if lipgloss.Width(row[col]) > width {
				return ""
			}
		}
		b.WriteByte('|')
		b.WriteString(strings.Repeat("x", width))
	}
	b.WriteString("|\n")
	delimiter := src[:first.Pos()-1]
	b.Write(delimiter[bytes.LastIndexByte(delimiter, '\n')+1:])
	b.WriteByte('\n')
	return b.String()
}

func (g *tableText) consume(runs *textRuns, row, col int, line string) bool {
	plain := ansi.Strip(line)
	if strings.TrimLeft(plain, " ") != g.lines[0] {
		return false
	}
	part := g.lines[0]
	g.lines = g.lines[1:]
	col += len(plain) - len(part)
	switch {
	case strings.HasPrefix(part, "├"):
		g.cells = g.cells[1:]
		g.first = true
	case strings.HasPrefix(part, "│"):
		for i, source := range g.cells[0] {
			start := g.columns[i] + 1
			padded := ansi.Cut(part, start, g.columns[i+1])
			value := strings.Trim(padded, " ")
			if value == "" {
				continue
			}
			source = ansi.Strip(source)
			left := strings.TrimLeft(source, " ")
			before := source[:len(source)-len(left)]
			g.cells[0][i] = strings.TrimPrefix(left, value)
			if g.first {
				before = "\n"
				g.first = false
			}
			*runs = append(*runs, textRun{row: row, col: col + start + strings.Index(padded, value), text: value, before: before, field: i + 1})
		}
	}
	return true
}
