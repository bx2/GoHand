package cli

import (
	"bytes"
	"regexp"
	"slices"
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
	// The library tracks brackets before discarding comment lines. An
	// unmatched '[' in a comment can otherwise swallow the next edge.
	if strings.Contains(body, "%%") {
		lines := slices.DeleteFunc(strings.Split(body, "\n"), func(line string) bool {
			return strings.HasPrefix(strings.TrimSpace(line), "%%")
		})
		body = strings.Join(lines, "\n")
	}
	flow, ok := inspectMermaid(body)
	if !ok {
		return ""
	}
	// Keep natural spacing: tighter layouts can detach return edges or
	// collapse both arrowheads of a bidirectional edge onto the same cell.
	out, err := render.RenderDiagram(body, diagram.DefaultConfig())
	if err != nil || strings.TrimSpace(out) == "" || (flow != nil && !flow.intact(out)) {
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

	// The ER parser is lenient: its lone-entity form accepts any one- or
	// two-word line, turning stray prose into phantom entity boxes. Only
	// admit a strict subset of the ER grammar; everything else stays source.
	erEntity    = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)(\[[^\[\]]*\])?$`)
	erBlockOpen = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)(\[[^\[\]]*\])?\s*\{$`)
	erAttr      = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_.]+)\s+(?:"[^"]*"|[\pL\pN_.]+)(\s+(PK|FK|UK)(\s*,\s*(PK|FK|UK))*)?(\s+"[^"]*")?$`)
	erRelation  = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)\s+(\|\||\|o|o\||\}o|o\{|\}\||\|\{)\s*(--|\.\.|\-\.|\.\-)\s*(\|\||\|o|o\||\}o|o\{|\}\||\|\{)\s+(?:"[^"]*"|[\pL\pN_]+)\s*:\s*.*$`)
)

// Crossing or parallel edges can overwrite one another without a render
// error. Check for missing arrowheads and labels before showing the grid.
type flowCheck struct {
	heads  int
	labels []string
}

func (f *flowCheck) intact(grid string) bool {
	heads := 0
	for _, r := range grid {
		if strings.ContainsRune("▲▼◄►◥◤◢◣●✕", r) {
			heads++
		}
	}
	if heads != f.heads {
		return false
	}
	for _, label := range f.labels {
		if !strings.Contains(grid, label) {
			return false
		}
	}
	return true
}

func inspectMermaid(body string) (*flowCheck, bool) {
	input, _ := diagram.StripFrontmatter(body)
	if strings.Contains(input, `\n`) {
		return nil, false
	}
	// The ER parser is lenient enough to render a mixed-type body as
	// nonsense entity boxes. Require exactly one diagram declaration.
	decls := 0
	for line := range strings.SplitSeq(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		if strings.EqualFold(line, "sequenceDiagram") || strings.EqualFold(line, "erDiagram") || flowHeader.MatchString(line) {
			decls++
		}
	}
	if decls != 1 {
		return nil, false
	}
	var flow *flowCheck
	edges, nodes := 0, 0
	for line := range strings.SplitSeq(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if flow == nil {
			// A semicolon can start another statement. The sequence parser
			// would silently absorb it into the preceding message.
			if strings.EqualFold(line, "sequenceDiagram") || strings.EqualFold(line, "erDiagram") {
				if strings.Contains(input, ";") {
					return nil, false
				}
				return nil, !strings.EqualFold(line, "erDiagram") || validERBody(input)
			}
			if !flowHeader.MatchString(line) {
				return nil, false
			}
			flow = &flowCheck{}
			continue
		}
		if strings.ContainsAny(line, `;\`) || strings.Contains(line, "%%") || strings.Contains(strings.ToLower(line), "<br") {
			return nil, false
		}
		parts := flowEdge.Split(line, -1)
		// The graph parser matches labeled and bidirectional edges before
		// ordinary arrows, so chaining them can silently change endpoints.
		if len(parts) > 2 && strings.Contains(line, "<-->") {
			return nil, false
		}
		// Each edge has one head, except open (---) and two-way edges.
		flow.heads += len(parts) - 1 - strings.Count(line, "---") + strings.Count(line, "<-->")
		edges += len(parts) - 1
		nodes += len(parts)
		// The library retains five full canvases per edge. Cap the edge
		// count more aggressively for long inputs (wide labels) before
		// layout, even when the result would be too wide to display.
		if edges > 12 || nodes > 24 || len(line) > 160 || len(input) > 512 || edges*len(input) > 2500 {
			return nil, false
		}
		for i, part := range parts {
			part = strings.TrimSpace(part)
			if i == 1 && len(parts) == 2 && strings.HasPrefix(part, "|") {
				label, rest, ok := strings.Cut(part[1:], "|")
				if !ok || label == "" {
					return nil, false
				}
				flow.labels = append(flow.labels, label)
				part = strings.TrimSpace(rest)
			}
			if part == "end" || strings.Contains(part, "|") || !flowNode.MatchString(part) {
				return nil, false
			}
		}
	}
	return flow, nodes > 0
}

// validERBody checks every erDiagram line against a strict grammar: lone or
// aliased entities, attribute blocks, and crow's-foot relationships with a
// label. Prose, styling and direction lines fall back to source.
func validERBody(input string) bool {
	inBlock := false
	for line := range strings.SplitSeq(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") || strings.EqualFold(line, "erDiagram") {
			continue
		}
		if strings.Contains(line, "%%") {
			return false
		}
		switch {
		case inBlock:
			if line == "}" {
				inBlock = false
				continue
			}
			if !erAttr.MatchString(line) {
				return false
			}
		case erBlockOpen.MatchString(line):
			inBlock = true
		case erEntity.MatchString(line), erRelation.MatchString(line):
		default:
			return false
		}
	}
	return !inBlock
}
