package cli

import (
	"bytes"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"

	"gohand/internal/mermaid"
)

// Only Continue sees an explicit closing fence. Close also runs at EOF
// or when a containing quote/list ends, including in a partial reply.
type replyFenceParser struct{ parser.BlockParser }

func (p replyFenceParser) Continue(node ast.Node, reader gmtext.Reader, ctx parser.Context) parser.State {
	state := p.BlockParser.Continue(node, reader, ctx)
	if state == parser.Close && bytes.EqualFold(node.(*ast.FencedCodeBlock).Language(reader.Source()), []byte("mermaid")) {
		node.SetAttributeString("mermaid", true)
	}
	return state
}

// The reply cache owns settled rows. Keep just the last layout while a
// closing fence moves from the streaming tail into the settled reply.
type mermaidCache struct {
	source   string
	width    int
	grid     string
	required int
}

func (c *mermaidCache) render(block *ast.FencedCodeBlock, src []byte, width int) (string, int) {
	body := string(block.Lines().Value(src))
	if body != c.source || width != c.width {
		c.source, c.width = body, width
		c.grid, c.required = renderMermaid(body, width)
	}
	return c.grid, c.required
}

func renderMermaid(body string, width int) (grid string, required int) {
	// A malformed model response must not take down the interactive session.
	defer func() {
		if recover() != nil {
			grid, required = "", 0
		}
	}()
	// Printable ASCII and the renderer's drawing glyphs occupy one cell.
	// Let layout reject wide diagrams before drawing unless entities, tabs
	// or Unicode could change the width seen by the terminal.
	options := mermaid.Options{MaxWidth: width, TryAlternate: true}
	for _, r := range body {
		if r == '&' || r > '~' || r < ' ' && r != '\n' {
			options.RejectCombiningMarks = true
			options.LineWidth = func(line string) int { return ansi.StringWidth(strings.TrimRight(text(line), " ")) }
			break
		}
	}
	art, ok := mermaid.Render(body, options)
	if !ok {
		return "", art.RequiredWidth
	}
	// Drop empty routing rows without shifting the diagram horizontally.
	grid = strings.Trim(text(strings.Join(art.PlainLines, "\n")), "\n")
	return grid, 0
}
