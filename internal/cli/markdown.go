package cli

import (
	"regexp"
	"strconv"
	"strings"

	"charm.land/glamour/v2"
	md "charm.land/glamour/v2/ansi"
	"github.com/charmbracelet/x/ansi"
)

var replyStyles = &md.StyleConfig{}
var replySGR = regexp.MustCompile(`^\x1b\[(?:[01349];)*(?:[01349]|38;5;[0-9]{1,3}(?:;[1349])*)?m$`)

func markdownStyles(c paletteColors, light, noColor bool) *md.StyleConfig {
	s := &md.StyleConfig{}
	s.Heading.Bold, s.Heading.BlockSuffix = new(true), "\n"
	s.H1.Italic, s.H1.Underline = new(true), new(true)
	s.Emph.Italic, s.Strong.Bold, s.Strikethrough.CrossedOut = new(true), new(true), new(true)
	s.Item.BlockPrefix, s.Enumeration.BlockPrefix, s.List.LevelIndent = "- ", ". ", 2
	s.Task.Ticked, s.Task.Unticked = "[x] ", "[ ] "
	s.BlockQuote.Indent, s.BlockQuote.IndentToken, s.BlockQuote.Italic = new(uint(1)), new("▌ "), new(true)
	s.HorizontalRule = md.StylePrimitive{BlockPrefix: "\n", Format: "---", BlockSuffix: "\n"}
	s.LinkText.Underline = new(true)
	s.Link.Prefix, s.Link.Suffix = "(", ")"
	if !noColor {
		s.LinkText.Color, s.Link.Color = new(strconv.Itoa(c.accent)), new(strconv.Itoa(c.dim))
		s.BlockQuote.Color = s.Link.Color
		s.HorizontalRule.Color, s.Code.Color = new(strconv.Itoa(c.rule)), new(strconv.Itoa(c.code))
		s.CodeBlock.Chroma = syntaxStyles(light)
	}
	s.ImageText, s.Image = s.LinkText, s.Link
	return s
}

func syntaxStyles(light bool) *md.Chroma {
	color := func(dark, paper string) md.StylePrimitive {
		if light {
			return md.StylePrimitive{Color: &paper}
		}
		return md.StylePrimitive{Color: &dark}
	}
	keyword := color("#A48BFF", "#6B3FF2")
	name := color("#8FB6FF", "#2A5FD1")
	comment := color("#9C9CA1", "#66666B")
	comment.Italic = new(true)
	return &md.Chroma{
		Comment: comment, Keyword: keyword, NameTag: keyword,
		NameFunction: name, NameClass: name, NameAttribute: name, NameDecorator: name,
		LiteralNumber: color("#EDC27A", "#8A5300"), LiteralString: color("#9AD9AE", "#22723F"),
		Error: color("#FF6B6B", "#CF222E"), GenericInserted: color("#7EE2A8", "#1A7F37"),
		GenericDeleted: color("#FFA8B4", "#CF222E"), GenericSubheading: keyword,
	}
}

type renderedReply struct {
	source string
	rows   []string
}

type markdownCache struct {
	width    int
	styles   *md.StyleConfig
	renderer *glamour.TermRenderer
	replies  map[int]renderedReply
}

func (m *markdownCache) lines(pos int, source string, width int) []string {
	width = max(1, width)
	if m.width != width || m.styles != replyStyles {
		*m = markdownCache{width: width, styles: replyStyles, replies: make(map[int]renderedReply)}
	}
	if cached, ok := m.replies[pos]; ok && cached.source == source {
		return cached.rows
	}
	rows := m.render(text(source))
	m.replies[pos] = renderedReply{source, rows}
	return rows
}

func (m *markdownCache) render(source string) []string {
	if m.renderer == nil {
		var err error
		m.renderer, err = glamour.NewTermRenderer(
			glamour.WithWordWrap(m.width),
			glamour.WithStyles(*m.styles),
			glamour.WithTableWrap(true),
		)
		if err != nil {
			return wrapStyled(source, m.width)
		}
	}
	out, err := m.renderer.Render(source)
	if err != nil {
		m.renderer = nil
		return wrapStyled(source, m.width)
	}
	var rows []string
	end := 0
	for line := range strings.SplitSeq(out, "\n") {
		line = markdownLine(strings.TrimRight(line, " "))
		if line == "" && len(rows) == 0 {
			continue
		}
		rows = append(rows, line)
		if line != "" {
			end = len(rows)
		}
	}
	return rows[:end]
}

func markdownLine(line string) string {
	if !strings.Contains(line, "\x1b") {
		return safe(line)
	}
	var b strings.Builder
	end := 0
	for len(line) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(line, 0, nil)
		line = line[n:]
		if width == 0 && !replySGR.MatchString(seq) {
			continue
		}
		adjacentReset := end > 0 && end == b.Len() && (seq == reset || seq == ansi.ResetStyle)
		b.WriteString(seq)
		if width > 0 && seq != " " || adjacentReset {
			end = b.Len()
		}
	}
	return b.String()[:end]
}
