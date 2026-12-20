package cli

import (
	"regexp"
	"strconv"
	"strings"

	md "charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	gmtext "github.com/yuin/goldmark/text"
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

type markdownLinks struct {
	tags    map[string]string
	targets map[string]string
}

func (l *markdownLinks) add(target string) {
	if l.tags[target] != "" {
		return
	}
	if l.tags == nil {
		l.tags = make(map[string]string)
		l.targets = make(map[string]string)
	}
	tag := ansi.SetHyperlink(strconv.Itoa(len(l.tags) + 1))
	l.tags[target], l.targets[tag] = tag, target
}

func (l markdownLinks) tag(seq string) string {
	if len(l.tags) == 0 || !strings.HasPrefix(seq, "\x1b]8;") || !strings.HasSuffix(seq, "\a") {
		return ""
	}
	if seq == ansi.ResetHyperlink() || l.targets[seq] != "" {
		return seq
	}
	_, target, _ := strings.Cut(seq[4:len(seq)-1], ";")
	return l.tags[target]
}

type renderedReply struct {
	source string
	rows   []string
	runs   textRuns
	links  linkSpans
}

type markdownCache struct {
	width    int
	styles   *md.StyleConfig
	renderer *replyRenderer
	replies  map[int]renderedReply
	stream   markdownStream
}

func (m *markdownCache) prepare(width int) {
	width = max(1, width)
	if m.width != width || m.styles != replyStyles {
		*m = markdownCache{width: width, styles: replyStyles, replies: make(map[int]renderedReply)}
	}
	if m.renderer == nil {
		m.renderer = newReplyRenderer(m.width, m.styles)
	}
}

func (m *markdownCache) lines(pos int, source string, width int) renderedReply {
	m.prepare(width)
	if cached, ok := m.replies[pos]; ok && cached.source == source {
		return cached
	}
	reply := m.render(text(source))
	reply.source = source
	m.replies[pos] = reply
	return reply
}

func (m *markdownCache) render(source string) renderedReply {
	src := []byte(source)
	doc := m.renderer.parser.Parse(gmtext.NewReader(src))
	out, grids, err := m.renderer.render(src, doc)
	if err != nil {
		m.renderer = nil
		out = source
	}
	return m.appendRows(renderedReply{}, out, grids).trimmed()
}

// Keep blank rows between blocks until the entire reply has been assembled.
func (m *markdownCache) appendRows(reply renderedReply, out string, grids []*tableText) renderedReply {
	if out == "" {
		return reply
	}
	var links markdownLinks
	if m.renderer != nil {
		links = m.renderer.links
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		line = markdownLine(strings.TrimRight(line, " "), links)
		if line == "" && len(reply.rows) == 0 {
			continue
		}
		prefix := ""
		for strings.HasPrefix(line, "▌ ") {
			prefix += "▌ "
			line = strings.TrimPrefix(line, "▌ ")
		}
		row, col := len(reply.rows), ansi.StringWidth(prefix)
		if len(grids) > 0 && grids[0].consume(&reply.runs, row, col, line) {
			if len(grids[0].lines) == 0 {
				grids = grids[1:]
			}
			reply.rows = append(reply.rows, prefix+reply.links.markdown(row, col, line, links.targets))
			continue
		}
		lines := []string{line}
		if room := max(1, m.width-col); ansi.StringWidth(line) > room {
			lines = strings.Split(lipgloss.Wrap(line, room, ""), "\n")
		}
		reply.runs.wrapped(row, col, line, lines)
		for i, part := range lines {
			reply.rows = append(reply.rows, prefix+reply.links.markdown(row+i, col, part, links.targets))
		}
		reply.links.plain(row, col, line, lines)
	}
	return reply
}

func (reply renderedReply) trimmed() renderedReply {
	for len(reply.rows) > 0 && reply.rows[len(reply.rows)-1] == "" {
		reply.rows = reply.rows[:len(reply.rows)-1]
	}
	reply.runs = reply.runs[:reply.runs.from(len(reply.rows))]
	return reply
}

func markdownLine(line string, links markdownLinks) string {
	if !strings.Contains(line, "\x1b") {
		return safe(line)
	}
	var b strings.Builder
	end := 0
	for len(line) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(line, 0, nil)
		line = line[n:]
		if width == 0 && !replySGR.MatchString(seq) {
			if tag := links.tag(seq); tag != "" {
				b.WriteString(tag)
				if tag == ansi.ResetHyperlink() {
					end = b.Len()
				}
			}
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
