package cli

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

type clickTarget struct{ link, image string }

type linkSpan struct {
	row, start, end int
	target          clickTarget
}

type linkSpans []linkSpan

func (links *linkSpans) appendAt(other linkSpans, row, col int) {
	for _, link := range other {
		link.row += row
		link.start += col
		link.end += col
		*links = append(*links, link)
	}
}

func (links linkSpans) at(row, col int) clickTarget {
	for _, link := range links {
		if link.row == row && col >= link.start && col < link.end {
			return link.target
		}
	}
	return clickTarget{}
}

func (u *app) targetAt(x, y int) clickTarget {
	if image := u.imageAt(x, y); image != nil {
		return clickTarget{image: image.url}
	}
	s := &u.selection
	if x < 0 || x >= s.width || y < 0 {
		return clickTarget{}
	}
	if row := s.top + y; row < s.end {
		return s.links.at(row, x)
	}
	return u.draftMarkers.at(y, x)
}

func (links *linkSpans) markdown(row, col int, line string, targets map[string]string) string {
	if !strings.Contains(line, "\x1b]8;") {
		return line
	}
	var out strings.Builder
	var target string
	start := col
	for len(line) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(line, 0, nil)
		line = line[n:]
		if strings.HasPrefix(seq, "\x1b]8;") {
			if target != "" && start < col {
				*links = append(*links, linkSpan{row, start, col, clickTarget{link: target}})
			}
			target = targets[seq]
			start = col
			continue
		}
		out.WriteString(seq)
		col += width
	}
	return out.String()
}

var bareLink = regexp.MustCompile("(?i)(?:https?://|file:///)[^\\s<>\"'`]+|(?:[~/\\pL\\pN._-]+/)*[\\pL\\pN._-]+\\.(?:png|jpe?g|gif|webp|bmp|tiff?|avif|heic|svg|pdf|html?)\\b")

func (links *linkSpans) markers(row, col int, source string, lines []string, refs map[string]string) {
	if len(refs) == 0 {
		return
	}
	links.wrapped(row, col, source, lines, imageMarker.FindAllStringIndex(source, -1), func(key string) clickTarget { return clickTarget{image: refs[key]} })
}

func plainTarget(raw string) clickTarget {
	target := strings.TrimRight(raw, ".,;!?:")
	for _, pair := range []string{"()", "[]", "{}"} {
		extra := strings.Count(target, pair[1:]) - strings.Count(target, pair[:1])
		for extra > 0 && strings.HasSuffix(target, pair[1:]) {
			target = target[:len(target)-1]
			extra--
		}
	}
	return clickTarget{link: target}
}

func (links *linkSpans) plain(row, col int, source string, lines []string) {
	if !strings.Contains(source, "://") && !strings.Contains(source, ".") {
		return
	}
	plain := ansi.Strip(source)
	matches := bareLink.FindAllStringIndex(plain, -1)
	kept := matches[:0]
	for _, m := range matches {
		if m[0] > 0 && !strings.ContainsRune(" \t(<[{'\"`=:|", rune(plain[m[0]-1])) {
			continue
		}
		if m[1] < len(plain) && !strings.Contains(plain[m[0]:m[1]], "://") && strings.ContainsRune("/-_", rune(plain[m[1]])) {
			continue
		}
		kept = append(kept, m)
	}
	if len(kept) > 0 {
		links.wrapped(row, col, plain, lines, kept, plainTarget)
	}
}

func (links *linkSpans) wrapped(row, col int, plain string, lines []string, matches [][]int, resolve func(string) clickTarget) {
	offset, i := 0, 0
	var part string
	for _, m := range matches {
		target := resolve(plain[m[0]:m[1]])
		if target == (clickTarget{}) {
			continue
		}
		end := m[1]
		if target.link != "" {
			end = m[0] + len(target.link)
		}
		for i < len(lines) {
			if part == "" {
				part = strings.TrimRight(ansi.Strip(lines[i]), " ")
				if i > 0 {
					offset = len(plain) - len(strings.TrimLeft(plain[offset:], " "))
				}
				if !strings.HasPrefix(plain[offset:], part) {
					return
				}
			}
			lo, hi := max(0, m[0]-offset), min(len(part), end-offset)
			if lo < hi {
				start := col + ansi.StringWidth(part[:lo])
				stop := start + ansi.StringWidth(part[lo:hi])
				*links = append(*links, linkSpan{row + i, start, stop, target})
			}
			if offset+len(part) >= end {
				break
			}
			offset += len(part)
			part = ""
			i++
		}
	}
}

var errLink = errors.New("unsupported link")

func linkDestination(dir, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || strings.Contains(raw, `\`) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errLink
	}
	switch u.Scheme {
	case "http", "https":
		if u.Hostname() == "" {
			return "", errLink
		}
		return u.String(), nil
	case "file", "":
		if u.Host != "" && (u.Scheme != "file" || !strings.EqualFold(u.Host, "localhost")) {
			return "", errLink
		}
	default:
		return "", errLink
	}
	path := u.Path
	if path == "" || strings.HasPrefix(path, "//") || strings.IndexFunc(path, unicode.IsControl) >= 0 || u.Scheme == "file" && !filepath.IsAbs(path) {
		return "", errLink
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	if !filepath.IsAbs(path) || !viewableFile(path) {
		return "", errLink
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !viewableFile(real) {
		return "", errLink
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
		return "", errLink
	}
	return real, nil
}

func viewableFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff", ".avif", ".heic", ".svg", ".pdf", ".html", ".htm", ".md", ".txt", ".csv", ".json":
		return true
	}
	return false
}
