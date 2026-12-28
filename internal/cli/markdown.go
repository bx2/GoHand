package cli

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	md "charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	gmtext "github.com/yuin/goldmark/text"

	"gohand/internal/anchors"
	"gohand/internal/files"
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
	anchored bool
	gutter   int
	refs     map[int]string // first rendered row → canonical reference
	source   string
	rows     []string
	runs     textRuns
}

type markdownCache struct {
	dir      string
	width    int
	styles   *md.StyleConfig
	renderer *replyRenderer
	replies  map[int]renderedReply
	stream   markdownStream
}

func (m *markdownCache) prepare(width int) {
	width = max(1, width)
	if m.width != width || m.styles != replyStyles {
		*m = markdownCache{dir: m.dir, width: width, styles: replyStyles, replies: make(map[int]renderedReply)}
	}
	if m.renderer == nil {
		m.renderer = newReplyRenderer(m.width, m.styles)
		m.renderer.dir = m.dir
	}
}

func (m *markdownCache) lines(pos int, source string, width int) renderedReply {
	return m.completed(pos, source, width, false)
}

// Only the digits belong in the gutter. Keep the full reference for clicks.
func anchorDigits(ref string) string {
	digits, _, _ := strings.Cut(strings.TrimPrefix(ref, "#"), "v")
	return digits
}

func (m *markdownCache) completed(pos int, source string, width int, anchored bool) renderedReply {
	m.prepare(width)
	if cached, ok := m.replies[pos]; ok && cached.source == source && cached.anchored == anchored {
		return cached
	}
	var markers []anchors.Marker
	gutter := 4
	if anchored {
		for _, marker := range anchors.Parse(source) {
			if strings.Contains(marker.Ref, "v") {
				markers = append(markers, marker)
				gutter = max(gutter, len(anchorDigits(marker.Ref))+1)
			}
		}
	}
	// Don't invalidate the whole history cache for a wider label.
	layout := m
	if gutter > 4 {
		layout = &markdownCache{dir: m.dir}
		layout.prepare(width - (gutter - 4))
	}
	tag := ""
	if len(markers) > 0 {
		tag = "\x01" + files.ID(8)
	}
	reply := layout.renderMarked(markedSource(source, markers, tag), markers, tag)
	reply.source, reply.anchored, reply.gutter = source, anchored, gutter
	m.replies[pos] = reply
	return reply
}

// Keep the paragraph in its Markdown document (including link definitions),
// but distinguish its prefix from literal examples after rendering. Use a
// per-render tag because Markdown entities can synthesize control bytes.
func markedSource(source string, markers []anchors.Marker, tag string) string {
	if len(markers) == 0 {
		return text(source)
	}
	var b strings.Builder
	start := 0
	for _, marker := range markers {
		b.WriteString(text(source[start:marker.Start]))
		b.WriteString(tag + marker.Ref + " ")
		start = marker.End
	}
	b.WriteString(text(source[start:]))
	return b.String()
}

func (m *markdownCache) render(source string) renderedReply {
	return m.renderMarked(source, nil, "")
}

func (m *markdownCache) renderMarked(source string, markers []anchors.Marker, tag string) renderedReply {
	src := []byte(source)
	doc := m.renderer.parser.Parse(gmtext.NewReader(src))
	out, grids, err := m.renderer.render(src, doc)
	if err != nil {
		m.renderer = nil
		out = source
	}
	return m.appendMarkedRows(renderedReply{}, out, grids, markers, tag).trimmed()
}

// Keep blank rows between blocks until the entire reply has been assembled.
func (m *markdownCache) appendRows(reply renderedReply, out string, grids []*tableText) renderedReply {
	return m.appendMarkedRows(reply, out, grids, nil, "")
}

func (m *markdownCache) appendMarkedRows(reply renderedReply, out string, grids []*tableText, markers []anchors.Marker, tag string) renderedReply {
	if out == "" {
		return reply
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		var ref string
		if len(markers) > 0 {
			if body, ok := strings.CutPrefix(line, tag+markers[0].Ref+" "); ok {
				ref, line, markers = markers[0].Ref, body, markers[1:]
			}
		}
		tableRow := strings.Contains(line, "\x00")
		if tableRow {
			line = strings.ReplaceAll(line, "\x00", "")
		}
		line = m.renderer.markdownLine(strings.TrimRight(line, " "))
		if ref != "" && line != "" {
			if reply.refs == nil {
				reply.refs = make(map[int]string, len(markers)+1)
			}
			reply.refs[len(reply.rows)] = ref
		}
		if line == "" && len(reply.rows) == 0 {
			continue
		}
		prefix := ""
		for strings.HasPrefix(line, "▌ ") {
			prefix += "▌ "
			line = strings.TrimPrefix(line, "▌ ")
		}
		row, col := len(reply.rows), ansi.StringWidth(prefix)
		if tableRow && len(grids) > 0 && grids[0].consume(&reply.runs, row, col, line) {
			if len(grids[0].lines) == 0 {
				grids = grids[1:]
			}
			reply.rows = append(reply.rows, prefix+m.renderer.terminalLinks(line))
			continue
		}
		lines := []string{line}
		if room := max(1, m.width-col); ansi.StringWidth(line) > room {
			lines = strings.Split(lipgloss.Wrap(line, room, ""), "\n")
		}
		reply.runs.wrapped(row, col, line, lines)
		for _, part := range lines {
			reply.rows = append(reply.rows, prefix+m.renderer.terminalLinks(part))
		}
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

func terminalURI(raw, dir string) string {
	if len(raw) > 4000 || strings.Contains(raw, `\`) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Hostname() == "" {
			return ""
		}
	case "", "file":
		if u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "//") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
			return ""
		}
		if strings.HasPrefix(u.Path, "~/") {
			dir, _ = os.UserHomeDir()
			u.Path = u.Path[2:]
		}
		if !filepath.IsAbs(u.Path) {
			u.Path = filepath.Join(dir, u.Path)
		}
		if !filepath.IsAbs(u.Path) {
			return ""
		}
		u.Scheme = "file"
	default:
		return ""
	}
	return u.String()
}

func (r *replyRenderer) addLink(raw string) {
	if r.links[raw] != "" {
		return
	}
	uri := terminalURI(raw, r.dir)
	if uri == "" {
		return
	}
	if r.links == nil {
		r.links = make(map[string]string)
		r.native = make(map[string]string)
	}
	tag := ansi.SetHyperlink(strconv.Itoa(len(r.native) + 1))
	r.links[raw] = tag
	r.native[tag] = ansi.SetHyperlink(uri)
}

var linkTag = regexp.MustCompile("\x1b]8;;[0-9]+\a")

func (r *replyRenderer) terminalLinks(line string) string {
	if r == nil || len(r.native) == 0 || !strings.Contains(line, "\x1b]8;") {
		return line
	}
	return linkTag.ReplaceAllStringFunc(line, func(tag string) string { return r.native[tag] })
}

func (r *replyRenderer) markdownLine(line string) string {
	if !strings.Contains(line, "\x1b") {
		return safe(line)
	}
	var b strings.Builder
	end := 0
	linked := false
	for len(line) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(line, 0, nil)
		line = line[n:]
		if width == 0 && !replySGR.MatchString(seq) {
			if r != nil && len(r.links) > 0 && strings.HasPrefix(seq, "\x1b]8;") && strings.HasSuffix(seq, "\a") {
				_, raw, _ := strings.Cut(seq[4:len(seq)-1], ";")
				if linked {
					b.WriteString(ansi.ResetHyperlink())
					end = b.Len()
					linked = false
				}
				tag := r.links[raw]
				if r.native[seq] != "" {
					tag = seq
				}
				if tag != "" {
					b.WriteString(tag)
					linked = true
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
	if linked && end > 0 {
		return b.String()[:end] + ansi.ResetHyperlink()
	}
	return b.String()[:end]
}
