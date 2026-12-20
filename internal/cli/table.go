package cli

import (
	"bytes"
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

// Use Glamour's parser and ANSI elements, but lay out GFM tables before
// rendering the document: Glamour forces its tables to full width without edges.
type replyRenderer struct {
	parser parser.Parser
	blocks renderer.Renderer
	inline *md.ANSIRenderer
	ctx    md.RenderContext
	width  int
	border lipgloss.Style
	dir    string
	links  map[string]string
	native map[string]string
}

func newReplyRenderer(width int, styles *md.StyleConfig) *replyRenderer {
	markdown := goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()))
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
	var tables []*gfm.Table
	r.links, r.native = nil, nil
	allowLinks := !bytes.Contains(src, []byte("&#")) || !strings.Contains(html.UnescapeString(string(src)), "\x1b")
	if bytes.ContainsAny(src, "|[:") || bytes.Contains(src, []byte("www.")) {
		_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			var href []byte
			switch node := n.(type) {
			case *gfm.Table:
				tables = append(tables, node)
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
	for _, t := range tables {
		grid, layout, err := r.grid(t, src)
		if err != nil {
			return "", nil, err
		}
		if layout != nil {
			grids = append(grids, layout)
		}
		// Glamour decodes entities and backslash escapes in text nodes. The
		// cells have already gone through that step, so keep them literal.
		start := len(src)
		src = append(src, '\n')
		src = append(src, literalGrid.Replace(grid)...)
		src = append(src, '\n')
		parent := t.Parent()
		parent.ReplaceChild(parent, t, ast.NewTextSegment(gmtext.NewSegment(start, len(src))))
	}
	var out strings.Builder
	out.Grow(len(src))
	err := r.blocks.Render(&out, src, doc)
	return out.String(), grids, err
}

var literalGrid = strings.NewReplacer(`\`, `\\`, "&", "&amp;")

func (r *replyRenderer) grid(t *gfm.Table, src []byte) (string, *tableText, error) {
	width := r.width
	for p := t.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case ast.KindBlockquote, ast.KindListItem:
			width -= 2
		}
	}
	width = max(1, width)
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
