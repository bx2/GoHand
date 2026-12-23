package cli

import (
	"bytes"
	"strings"

	"github.com/AlexanderGrooff/mermaid-ascii/pkg/diagram"
	"github.com/AlexanderGrooff/mermaid-ascii/pkg/render"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
)

// Goldmark also emits a fenced block when the input ends mid-diagram.
// A closing fence, unlike the body lines, isn't included in Lines().
func closedMermaid(block *ast.FencedCodeBlock, src []byte) bool {
	lines := block.Lines()
	if lines.Len() == 0 || !bytes.EqualFold(block.Language(src), []byte("mermaid")) {
		return false
	}
	tail := bytes.TrimLeft(src[lines.At(lines.Len()-1).Stop:], " >\t")
	return bytes.HasPrefix(tail, []byte("```")) || bytes.HasPrefix(tail, []byte("~~~"))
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
	if lines.Len() > 64 || lines.At(lines.Len()-1).Stop-lines.At(0).Start > 4096 {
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
	if strings.Count(body, ";")+strings.Count(body, ">")+strings.Count(body, "&") > 64 {
		return ""
	}
	cfg := diagram.DefaultConfig()
	cfg.MaxWidth = width
	cfg.PaddingBetweenY = 2
	out, err := render.RenderDiagram(body, cfg)
	if err != nil || strings.TrimSpace(out) == "" {
		return ""
	}
	// Width fitting is best-effort for graphs and absent for sequence/ER.
	grid = strings.TrimRight(text(out), " \n")
	for line := range strings.SplitSeq(grid, "\n") {
		if ansi.StringWidth(strings.TrimRight(line, " ")) > width {
			return ""
		}
	}
	return grid
}
