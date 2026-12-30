package cli

import (
	"strings"

	"gohand/internal/anchors"
)

// Index completed paragraphs lazily, once per transcript entry, not per keystroke.
type topicIndex struct {
	next       int
	has        map[string]bool
	paragraphs []topicParagraph
}

type topicParagraph struct{ topic, revision, hint, lower string }

func (idx *topicIndex) matches(log []Item, query string) []choice {
	if idx.has == nil {
		idx.has = make(map[string]bool)
	}
	for _, e := range log[idx.next:] {
		if e["type"] != "assistant" || !e.Bool("anchored") {
			continue
		}
		body := e.String("text")
		for _, m := range anchors.Parse(body) {
			if m.Ref.Revision == 0 {
				continue
			}
			rev := m.Ref.String()
			topic, _, _ := strings.Cut(rev, "/")
			hint := strings.Join(strings.Fields(body[m.End:m.ParagraphEnd]), " ")
			idx.has[strings.ToLower(topic)] = true
			idx.has[strings.ToLower(rev)] = true
			idx.paragraphs = append(idx.paragraphs, topicParagraph{topic, rev, hint, strings.ToLower(hint)})
		}
	}
	idx.next = len(log)
	seen := map[string]bool{}
	var ids, revisions, content []choice
	for i := len(idx.paragraphs) - 1; i >= 0; i-- {
		p := idx.paragraphs[i]
		id := strings.ToLower(p.topic)
		if strings.HasPrefix(query, id) && strings.HasPrefix(strings.ToLower(p.revision), query) {
			row := choice{Label: "@" + p.revision, Hint: p.hint}
			if strings.EqualFold(p.revision, query) {
				ids = append(ids, row)
			} else if len(revisions) < 100 {
				revisions = append(revisions, row)
			}
		}
		if seen[id] {
			continue
		}
		row := choice{Label: "@" + p.topic, Hint: p.hint}
		switch {
		case strings.HasPrefix(id, query) && len(ids) < 100:
			ids = append(ids, row)
		case query != "" && strings.Contains(p.lower, query) && len(content) < 100:
			content = append(content, row)
		default:
			continue
		}
		seen[id] = true
	}
	return append(append(ids, revisions...), content...)
}
