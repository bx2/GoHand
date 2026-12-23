package cli

import (
	"bytes"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/spacedock-dev/mermaidtext"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"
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
	source string
	width  int
	grid   string
}

func (c *mermaidCache) render(block *ast.FencedCodeBlock, src []byte, width int) string {
	body := string(block.Lines().Value(src))
	if body != c.source || width != c.width {
		*c = mermaidCache{body, width, renderMermaid(body, width)}
	}
	return c.grid
}

func renderMermaid(body string, width int) (grid string) {
	// A malformed model response must not take down the interactive session.
	defer func() {
		if recover() != nil {
			grid = ""
		}
	}()
	// mermaidtext pads every fallback row to the first word's width, even
	// though we discard that frame. Give it a fixed title to avoid quadratic
	// allocation on malformed input. All diagram parsers ignore the comment.
	art, ok := mermaidtext.Render("%%\n"+body, mermaidtext.Options{MaxWidth: width})
	if !ok || art.Fallback {
		return ""
	}
	// Drop empty routing rows without shifting the diagram horizontally.
	grid = strings.Trim(text(strings.Join(art.PlainLines, "\n")), "\n")
	// Terminal cell widths can differ from mermaidtext (e.g. U+3164).
	for line := range strings.SplitSeq(grid, "\n") {
		if ansi.StringWidth(strings.TrimRight(line, " ")) > width {
			return ""
		}
	}
	return grid
}
