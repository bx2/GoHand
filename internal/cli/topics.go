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

type topicParagraph struct {
	topic, revision choice
	id, path, lower string
}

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
			rev := "@" + m.Ref.String()
			topic, _, _ := strings.Cut(rev, "/")
			hint := strings.Join(strings.Fields(body[m.End:m.ParagraphEnd]), " ")
			id, path := strings.ToLower(topic[1:]), strings.ToLower(rev[1:])
			idx.has[id], idx.has[path] = true, true
			idx.paragraphs = append(idx.paragraphs, topicParagraph{
				topic: choice{Label: topic, Hint: hint}, revision: choice{Label: rev, Hint: hint},
				id: id, path: path, lower: strings.ToLower(hint),
			})
		}
	}
	idx.next = len(log)
	seen := map[string]bool{}
	var ids, revisions, content []choice
	for i := len(idx.paragraphs) - 1; i >= 0; i-- {
		p := idx.paragraphs[i]
		if strings.HasPrefix(query, p.id) && strings.HasPrefix(p.path, query) {
			if p.path == query {
				ids = append(ids, p.revision)
			} else if len(revisions) < 100 {
				revisions = append(revisions, p.revision)
			}
		}
		if seen[p.id] {
			continue
		}
		switch {
		case strings.HasPrefix(p.id, query) && len(ids) < 100:
			ids = append(ids, p.topic)
		case query != "" && len(content) < 100 && strings.Contains(p.lower, query):
			content = append(content, p.topic)
		default:
			continue
		}
		seen[p.id] = true
		if len(ids) == 100 && len(query) < 3 {
			break
		}
		if len(content) == 100 && len(query) > 3 && !strings.Contains(query, "/") {
			break
		}
	}
	return append(append(ids, revisions...), content...)
}
