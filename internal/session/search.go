package session

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"gohand/internal/obj"
)

const searchPageSize = 8

type SearchPage struct {
	Matches []Event `json:"matches"`
	Cursor  int     `json:"cursor,omitempty"`
}

// Search uses the same branch as resume and export, never the editable
// transcript or files referenced by tools. Count excerpts from the start so
// new messages (including this search) don't shift a cursor for older hits.
func (s Session) Search(query string, cursor int) (SearchPage, error) {
	if strings.TrimSpace(query) == "" || utf8.RuneCountInString(query) > 200 {
		return SearchPage{}, errors.New("expected a nonblank query of at most 200 characters")
	}
	pattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	t, err := s.readTimeline(true)
	if err != nil {
		return SearchPage{}, err
	}
	page := SearchPage{Matches: []Event{}}
	for _, e := range t.visible {
		kind, text := e.String("type"), e.String("text")
		switch kind {
		case "user":
			if e.Bool("context_only") {
				kind = "shared"
			}
		case "assistant":
		case "tool_call", "tool_result":
			if e.String("name") == "session_search" {
				continue // don't return previous searches or their excerpts
			}
			text = e.String("result")
			if kind == "tool_call" {
				// JSON escaping would hide literal quotes and newlines in commands.
				text = e.String("name") + " " + fmt.Sprint(e.Get("args"))
			}
		default:
			continue
		}
		for from := 0; from < len(text); {
			loc := pattern.FindStringIndex(text[from:])
			if loc == nil {
				break
			}
			start, end := from+loc[0], from+loc[1]
			hit := e.Pick("turn", "name")
			hit["type"], hit["text"] = kind, excerpt(text, start, end)
			page.Matches = append(page.Matches, hit)
			if len(page.Matches) > searchPageSize {
				page.Matches = page.Matches[1:]
				page.Cursor++
			}
			if page.Cursor+len(page.Matches) == cursor {
				return page, nil
			}
			// Group nearby hits, but keep looking in long tool results.
			from = start + len(obj.Clip(text[start:], 200))
		}
	}
	return page, nil
}

func excerpt(text string, start, end int) string {
	for range 240 {
		if start == 0 {
			break
		}
		_, n := utf8.DecodeLastRuneInString(text[:start])
		start -= n
	}
	end += len(obj.Clip(text[end:], 240))
	s := text[start:end]
	if start > 0 {
		s = "…" + s
	}
	if end < len(text) {
		s += "…"
	}
	return s
}
