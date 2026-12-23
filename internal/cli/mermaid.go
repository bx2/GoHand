package cli

import (
	"bytes"
	"regexp"
	"slices"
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
	// Ignore full-line comments before checking the statement grammar.
	if strings.Contains(body, "%%") {
		lines := slices.DeleteFunc(strings.Split(body, "\n"), func(line string) bool {
			return strings.HasPrefix(strings.TrimSpace(line), "%%")
		})
		body = strings.Join(lines, "\n")
	}
	check, ok := inspectMermaid(body)
	if !ok {
		return ""
	}
	art, ok := mermaidtext.Render(body, mermaidtext.Options{MaxWidth: width})
	if !ok || art.Fallback || (check != nil && !check.intact(art)) {
		return ""
	}
	// Remove empty routing rows, preserving horizontal alignment. Keep the
	// source if labels were truncated or routing lost an edge.
	grid = strings.Trim(text(strings.Join(art.PlainLines, "\n")), "\n")
	if strings.Contains(grid, "…") {
		return ""
	}
	for line := range strings.SplitSeq(grid, "\n") {
		if ansi.StringWidth(strings.TrimRight(line, " ")) > width {
			return ""
		}
	}
	return grid
}

// Keep flowcharts to the subset whose edges we can check after layout.
var (
	flowHeader = regexp.MustCompile(`^(graph|flowchart)(\s+(LR|TD|TB))?;?$`)
	flowEdge   = regexp.MustCompile(`<-->|-->|-\.->|==>|---|--o|--x`)
	flowNode   = regexp.MustCompile(`^[\pL\pN_]+(\[[^\[\]]+\]|\([^()]+\)|\{[^{}]+\})?$`)

	// The ER parser is lenient: its lone-entity form accepts any one- or
	// two-word line, turning stray prose into phantom entity boxes. Only
	// admit a strict subset of the ER grammar; everything else stays source.
	erEntity    = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)(\[[^\[\]]*\])?$`)
	erBlockOpen = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)(\[[^\[\]]*\])?\s*\{$`)
	erAttr      = regexp.MustCompile(`^[\pL\pN_.]+\s+[\pL\pN_.]+(\s+(PK|FK|UK)(\s*,\s*(PK|FK|UK))*)?$`)
	erRelation  = regexp.MustCompile(`^(?:"[^"]*"|[\pL\pN_]+)\s+(\|\||\|o|o\||\}o|o\{|\}\||\|\{)(?:--|\.\.)(\|\||\|o|o\||\}o|o\{|\}\||\|\{)\s+(?:"[^"]*"|[\pL\pN_]+)\s*:\s*(.*)$`)
)

// Crossing or parallel edges can overwrite one another without a render
// error. Check for missing arrowheads and labels before showing the grid.
type edgeCheck struct {
	heads  int
	labels []string
}

func (f *edgeCheck) intact(art mermaidtext.Art) bool {
	heads := 0
	// Count only edge spans: a circle head is an ordinary lowercase o.
	var labels []string
	for _, line := range art.Lines {
		for _, span := range line {
			switch span.Role {
			case mermaidtext.RoleEdge:
				for _, r := range span.Text {
					if strings.ContainsRune("▲▼◄▶×o", r) {
						heads++
					}
				}
			case mermaidtext.RoleEdgeLabel:
				labels = append(labels, strings.TrimSpace(span.Text))
			}
		}
	}
	// Compare multisets: the same label can occur on multiple edges.
	slices.Sort(labels)
	slices.Sort(f.labels)
	return heads == f.heads && slices.Equal(labels, f.labels)
}

func inspectMermaid(input string) (*edgeCheck, bool) {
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
	var flow *edgeCheck
	pairs := make(map[[2]string]bool)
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
				if strings.EqualFold(line, "erDiagram") {
					return inspectER(input)
				}
				return nil, validSequence(input)
			}
			if !flowHeader.MatchString(line) {
				return nil, false
			}
			flow = &edgeCheck{}
			continue
		}
		if strings.ContainsAny(line, `;\`) || strings.Contains(line, "%%") || strings.Contains(strings.ToLower(line), "<br") {
			return nil, false
		}
		// mermaidtext silently skips these directives, even as node IDs.
		switch strings.ToLower(strings.Fields(line)[0]) {
		case "subgraph", "end", "classdef", "class", "style", "linkstyle", "click", "direction":
			return nil, false
		}
		parts := flowEdge.Split(line, -1)
		// Only count bidirectional heads on standalone edges.
		if len(parts) > 2 && strings.Contains(line, "<-->") {
			return nil, false
		}
		// Each edge has one head, except open (---) and two-way edges.
		flow.heads += len(parts) - 1 - strings.Count(line, "---") + strings.Count(line, "<-->")
		edges += len(parts) - 1
		nodes += len(parts)
		// Bound routing work on the interactive redraw path.
		if edges > 12 || nodes > 24 || len(line) > 160 || len(input) > 512 || edges*len(input) > 2500 {
			return nil, false
		}
		var previous string
		ops := flowEdge.FindAllString(line, -1)
		for i, part := range parts {
			part = strings.TrimSpace(part)
			if i == 1 && len(parts) == 2 && strings.HasPrefix(part, "|") {
				label, rest, ok := strings.Cut(part[1:], "|")
				if !ok || label == "" {
					return nil, false
				}
				flow.labels = append(flow.labels, strings.TrimSpace(label))
				part = strings.TrimSpace(rest)
			}
			if part == "end" || strings.Contains(part, "|") || !flowNode.MatchString(part) {
				return nil, false
			}
			id := part
			if pos := strings.IndexAny(part, "[({"); pos >= 0 {
				id = part[:pos]
			}
			if i > 0 {
				// An open edge has no head to count if another edge covers it.
				pair := [2]string{min(previous, id), max(previous, id)}
				open := ops[i-1] == "---"
				if wasOpen, seen := pairs[pair]; seen && (wasOpen || open) {
					return nil, false
				}
				pairs[pair] = open
			}
			previous = id
		}
	}
	return flow, nodes > 0
}

// mermaidtext ignores lifecycle and activation statements and treats
// bidirectional arrows as part of the sender's name.
func validSequence(input string) bool {
	for line := range strings.SplitSeq(input, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "activate", "deactivate", "create", "destroy", "title", "acctitle", "accdescr", "links", "link", "properties", "rect", "box":
			return false
		case "autonumber":
			if len(fields) != 1 {
				return false
			}
		}
		if strings.Contains(line, "<<-") || strings.Contains(line, ">>+") || strings.Contains(line, ">>-") {
			return false
		}
	}
	return true
}

// ER edges have no arrowheads. Check each label including its cardinalities.
func inspectER(input string) (*edgeCheck, bool) {
	cards := map[string]string{"||": "1", "|o": "0..1", "o|": "0..1", "}o": "0..*", "o{": "0..*", "}|": "1..*", "|{": "1..*"}
	check := &edgeCheck{}
	inBlock := false
	for line := range strings.SplitSeq(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") || strings.EqualFold(line, "erDiagram") {
			continue
		}
		if strings.Contains(line, "%%") {
			return nil, false
		}
		switch {
		case inBlock:
			if line == "}" {
				inBlock = false
				continue
			}
			if !erAttr.MatchString(line) {
				return nil, false
			}
		case erBlockOpen.MatchString(line):
			inBlock = true
		case erEntity.MatchString(line):
		default:
			m := erRelation.FindStringSubmatch(line)
			if m == nil {
				return nil, false
			}
			label := strings.Trim(m[3], `"`)
			if label != "" {
				label += " "
			}
			check.labels = append(check.labels, cards[m[1]]+" "+label+cards[m[2]])
		}
	}
	return check, !inBlock
}
