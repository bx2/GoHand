package cli

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/AlexanderGrooff/mermaid-ascii/pkg/diagram"
	"github.com/AlexanderGrooff/mermaid-ascii/pkg/render"
	"github.com/charmbracelet/x/ansi"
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
	lines := block.Lines()
	// Bound work on the terminal's redraw path, including long chains on a
	// single line. Above this budget leave the original code block intact.
	if lines.Len() == 0 || lines.Len() > 64 || lines.At(lines.Len()-1).Stop-lines.At(0).Start > 4096 {
		return ""
	}
	body := string(lines.Value(src))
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
	if !supportedMermaid(body) {
		return ""
	}
	cfg := diagram.DefaultConfig()
	// Keep natural spacing. The library's width fitter can collapse both
	// arrowheads of a bidirectional edge onto the same cell.
	cfg.PaddingBetweenY = 2
	out, err := render.RenderDiagram(body, cfg)
	if err != nil || strings.TrimSpace(out) == "" {
		return ""
	}
	grid = strings.TrimRight(text(out), " \n")
	for line := range strings.SplitSeq(grid, "\n") {
		if ansi.StringWidth(strings.TrimRight(line, " ")) > width {
			return ""
		}
	}
	return grid
}

// The graph parser silently turns unsupported statements into nodes. Only
// admit its simple, unambiguous forms: one statement per line, plain chains
// or a single edge with a pipe-delimited label. In particular, never pass
// fan-out (&) expressions: they can expand to a Cartesian product of edges.
var (
	flowHeader = regexp.MustCompile(`^(graph|flowchart)(\s+(LR|TD|TB))?;?$`)
	flowEdge   = regexp.MustCompile(`<-->|-->|-\.->|==>|---|--o|--x`)
	flowNode   = regexp.MustCompile(`^[\pL\pN_]+(-[\pL\pN_]+)*(\[[^\[\]]+\]|\([^()]+\)|\{[^{}]+\})?$`)
)

func supportedMermaid(body string) bool {
	input, _ := diagram.StripFrontmatter(body)
	if strings.Contains(input, `\n`) {
		return false
	}
	header := false
	edges, nodes := 0, 0
	for line := range strings.SplitSeq(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		if !header {
			// A semicolon can start another statement. The sequence parser
			// would silently absorb it into the preceding message.
			if strings.EqualFold(line, "sequenceDiagram") || strings.EqualFold(line, "erDiagram") {
				return !strings.Contains(input, ";")
			}
			if !flowHeader.MatchString(line) {
				return false
			}
			header = true
			continue
		}
		if strings.ContainsAny(line, `;\`) || strings.Contains(line, "%%") || strings.Contains(strings.ToLower(line), "<br") {
			return false
		}
		parts := flowEdge.Split(line, -1)
		// The graph parser matches labeled and bidirectional edges before
		// ordinary arrows, so chaining them can silently change endpoints.
		if len(parts) > 2 && strings.Contains(line, "<-->") {
			return false
		}
		edges += len(parts) - 1
		nodes += len(parts)
		// The library retains five full canvases per edge. Cap the edge
		// count more aggressively for long inputs (wide labels) before
		// layout, even when the result would be too wide to display.
		if edges > 12 || nodes > 24 || len(line) > 160 || len(input) > 512 || edges*len(input) > 2500 {
			return false
		}
		for i, part := range parts {
			part = strings.TrimSpace(part)
			if i == 1 && len(parts) == 2 && strings.HasPrefix(part, "|") {
				label, rest, ok := strings.Cut(part[1:], "|")
				if !ok || label == "" {
					return false
				}
				part = strings.TrimSpace(rest)
			}
			if part == "end" || strings.Contains(part, "|") || !flowNode.MatchString(part) {
				return false
			}
		}
	}
	return nodes > 0
}
