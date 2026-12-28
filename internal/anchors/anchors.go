// Package anchors implements the paragraph marker protocol shared by the
// interactive agent and the terminal. Offsets refer to the original Markdown.
package anchors

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

type Marker struct {
	Start, End int
	Ref        string
}

var prefix = regexp.MustCompile(`^\[(#(?:(?:` + positive + `|` + aliasPattern + `)(?:/?v` + positive + `)?)?)\] `)

// Parse only top-level paragraph starts, never examples in code, quotes,
// lists or tables, nor inline references in the middle of prose.
func Parse(body string) []Marker {
	if !strings.Contains(body, "[#") {
		return nil
	}
	src := []byte(body)
	md := goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList))
	doc := md.Parser().Parse(text.NewReader(src))
	var markers []Marker
	for p := doc.FirstChild(); p != nil; p = p.NextSibling() {
		if p.Kind() != ast.KindParagraph || p.Lines().Len() == 0 {
			continue
		}
		line := p.Lines().At(0)
		if line.Start > 0 && body[line.Start-1] != '\n' {
			continue
		}
		match := prefix.FindStringSubmatch(body[line.Start:line.Stop])
		if match != nil && strings.TrimSpace(body[line.Start+len(match[0]):line.Stop]) != "" {
			markers = append(markers, Marker{line.Start, line.Start + len(match[0]), match[1]})
		}
	}
	return markers
}

// Versions holds one counter per allocated idea; IDs are one-based.
type Versions []int

// Assign canonical occurrence labels. The model may suggest an existing
// idea but cannot reserve a number or roll back its version.
func (v *Versions) Assign(body string) (string, []int, []string) {
	markers := Parse(body)
	if len(markers) == 0 {
		return body, nil, nil
	}
	var out strings.Builder
	var ids []int
	var refs []string
	start := 0
	for _, m := range markers {
		base, _, _ := strings.Cut(m.Ref[1:], "/")
		if len(base) >= 3 && base[0] >= 'A' {
			base = base[:3]
		} else {
			base, _, _ = strings.Cut(base, "v")
		}
		id := markerID(base)
		if id <= 0 || id > len(*v) {
			*v = append(*v, 0)
			id = len(*v)
		}
		(*v)[id-1]++
		ref := fmt.Sprintf("#%dv%d", id, (*v)[id-1])
		ids = append(ids, id)
		refs = append(refs, ref)
		out.WriteString(body[start:m.Start])
		out.WriteString("[" + ref + "] ")
		start = m.End
	}
	out.WriteString(body[start:])
	return out.String(), ids, refs
}
