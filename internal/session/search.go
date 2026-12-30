package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"gohand/internal/obj"
)

const (
	searchPageSize = 8
	maxSavedHits   = 4096 // 128 KiB of positions on 64-bit systems
)

type SearchPage struct {
	Matches []Event `json:"matches"`
	Cursor  int     `json:"cursor,omitempty"`
}

type searchHit struct {
	row        span
	start, end int
}

type searchScan struct {
	pattern    *regexp.Regexp
	asciiQuery []byte
	event      searchEvent
	cursor     int
	hits       []searchHit
	turns      []int // number of excerpts before each primary user prompt
}

// Keep at most one query's positions for older pages. Neither the events nor
// the history index's unbounded slices belong in this process-wide snapshot.
var lastSearch atomic.Pointer[searchMemo]

type searchMemo struct {
	query  string
	prefix historyIndex
	hits   []searchHit
}

func (m *searchMemo) older(f *os.File, end int64, query string, cursor int) []searchHit {
	if m == nil || cursor <= 0 || cursor > len(m.hits) || query != m.query {
		return nil
	}
	// Tool calls and their results are normally appended between pages.
	// Rescan if the prefix changed or a rewind could have replaced any hits.
	n := end - m.prefix.Offset
	if n < 0 || n > 64<<10 {
		return nil
	}
	info, err := f.Stat()
	if err != nil || !m.prefix.matches(f, info) {
		return nil
	}
	tail := make([]byte, n)
	if _, err := f.ReadAt(tail, m.prefix.Offset); err != nil || mayContainJSON(tail, `"rewind"`) {
		return nil
	}
	return m.hits[:cursor]
}

// A quoted ASCII word such as "rewind" or "result" is either present
// literally or uses a Unicode escape. False positives only cost a decode.
func mayContainJSON(b []byte, word string) bool {
	return bytes.Contains(b, []byte(word)) || bytes.Contains(b, []byte(`\u`))
}

// Search uses the same branch as resume and export, never the editable
// transcript or files referenced by tools. Count excerpts from the start so
// new messages (including this search) don't shift a cursor for older hits.
func (s Session) Search(query string, cursor int) (SearchPage, error) {
	if strings.TrimSpace(query) == "" || utf8.RuneCountInString(query) > 200 {
		return SearchPage{}, errors.New("expected a nonblank query of at most 200 characters")
	}
	f, err := os.Open(s.File(HistoryFile))
	if err != nil {
		return SearchPage{}, err
	}
	defer f.Close()
	x, err := s.indexFor(f)
	if err != nil {
		return SearchPage{}, err
	}
	if hits := lastSearch.Load().older(f, x.Offset, query, cursor); hits != nil {
		return searchPage(f, hits, query)
	}
	q := searchScan{pattern: regexp.MustCompile("(?i)" + regexp.QuoteMeta(query)), cursor: cursor, asciiQuery: []byte(query)}
	if !lowerASCII(q.asciiQuery) {
		q.asciiQuery = nil
	}
	if err := q.scan(f, x); err != nil {
		return SearchPage{}, err
	}
	page, err := searchPage(f, q.hits, query)
	if err == nil && cursor == 0 && len(q.hits) > searchPageSize && len(q.hits) <= maxSavedHits && x.Boundary != "" {
		prefix := historyIndex{Device: x.Device, Inode: x.Inode, Offset: x.Offset, Modified: x.Modified, Boundary: x.Boundary}
		lastSearch.Store(&searchMemo{strings.Clone(query), prefix, slices.Clone(q.hits)})
	}
	return page, err
}

// Reuse a line buffer across the same non-trace ranges as conversation. Keep
// file positions, not event payloads, until rewinds have settled the branch.
func (q *searchScan) scan(f *os.File, x *historyIndex) error {
	buf := make([]byte, 64<<10)
	var row span
	for _, skip := range append(slices.Clip(x.Traces), span{Start: x.Offset}) {
		sc := bufio.NewScanner(io.NewSectionReader(f, row.End, skip.Start-row.End))
		sc.Buffer(buf, math.MaxInt)
		sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
			n, line, err := bufio.ScanLines(data, atEOF)
			row = span{row.End, row.End + int64(n)} // include CRLF or a missing final newline
			return n, line, err
		})
		for sc.Scan() {
			q.record(row, sc.Bytes())
		}
		if err := sc.Err(); err != nil {
			return err
		}
		row.End = skip.End
	}
	return nil
}

// Keep the exact map keys and value types of an Event, but unquote the
// largest field into reusable scratch space rather than a new string.
type searchEvent struct {
	Fields Event        `json:",embed"`
	Result searchOutput `json:"result,case:strict"`
}

func (e *searchEvent) decode(line []byte, kind string) error {
	clear(e.Fields)
	e.Result = e.Result[:0]
	if kind != "finish" && mayContainJSON(line, `"result"`) {
		return json.Unmarshal(line, e)
	}
	// Direct map decoding avoids per-field reflection on ordinary messages.
	if err := json.Unmarshal(line, &e.Fields); err != nil {
		return err
	}
	if kind == "finish" {
		e.Fields = e.Fields.Pick("type", "outcome", "timestamp", "summary")
	}
	return nil
}

type searchOutput []byte

func (out *searchOutput) UnmarshalJSON(b []byte) error {
	*out = (*out)[:0]
	if b[0] != '"' {
		var ignored any
		return json.Unmarshal(b, &ignored)
	}
	// JSON syntax is already validated. AppendUnquote replaces invalid
	// UTF-8 with the same replacement characters as encoding/json.
	*out, _ = jsontext.AppendUnquote(*out, b)
	return nil
}

func (q *searchScan) record(row span, line []byte) {
	// A later rewind can still remove hits before the cursor.
	full := q.cursor > 0 && len(q.hits) == q.cursor
	if full && !mayContainJSON(line, `"rewind"`) {
		return
	}
	var header timelineRecord
	if json.Unmarshal(line, &header) != nil {
		return
	}
	if header.Type == "rewind" {
		if i := header.Users; i >= 0 && i < len(q.turns) {
			q.hits = q.hits[:q.turns[i]]
			q.turns = q.turns[:i]
		}
		return
	}
	// Match readTimeline's visibility first. On older or hand-edited rows,
	// the case-insensitive header and exact map key can disagree.
	switch header.Type {
	case "finish":
		if header.Outcome == "interrupted" {
			return
		}
	case "reminder_start", "user", "assistant", "reasoning", "tool_call", "tool_result", "context_edit", "interrupt", "compaction", "shell":
	default:
		return
	}
	if full || q.event.decode(line, header.Type) != nil {
		return
	}
	if header.Type == "user" && !header.Queued && !header.ContextOnly {
		q.turns = append(q.turns, len(q.hits))
	}
	_, text := q.event.content()
	q.match(row, text)
}

func (q *searchScan) match(row span, text []byte) {
	fold := q.asciiQuery != nil && lowerASCII(text)
	for from := 0; from < len(text); {
		var start, end int
		if fold {
			i := bytes.Index(text[from:], q.asciiQuery)
			if i < 0 {
				break
			}
			start, end = from+i, from+i+len(q.asciiQuery)
		} else {
			loc := q.pattern.FindIndex(text[from:])
			if loc == nil {
				break
			}
			start, end = from+loc[0], from+loc[1]
		}
		q.hits = append(q.hits, searchHit{row, start, end})
		if len(q.hits) == q.cursor {
			return
		}
		// Group nearby hits, but keep looking in long tool results.
		from = start
		for i := 0; i < 200 && from < len(text); i++ {
			_, n := utf8.DecodeRune(text[from:])
			from += n
		}
	}
}

// Only fold scratch buffers. The Unicode regexp handles non-ASCII text,
// including folds that change byte width (e.g. K and the Kelvin sign).
func lowerASCII(b []byte) bool {
	for i, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return true
}

func (r searchEvent) content() (string, []byte) {
	e := r.Fields
	kind := e.String("type")
	switch kind {
	case "user":
		if e.Bool("context_only") {
			kind = "shared"
		}
		return kind, []byte(e.String("text"))
	case "assistant":
		return kind, []byte(e.String("text"))
	case "tool_call", "tool_result":
		if e.String("name") == "session_search" {
			break // don't return previous searches or their excerpts
		}
		if kind == "tool_call" {
			// JSON escaping would hide literal quotes and newlines in commands.
			return kind, []byte(e.String("name") + " " + fmt.Sprint(e.Get("args")))
		}
		return kind, r.Result
	}
	return "", nil
}

func searchPage(f *os.File, hits []searchHit, query string) (SearchPage, error) {
	page := SearchPage{Matches: []Event{}, Cursor: max(0, len(hits)-searchPageSize)}
	var row span
	var buf []byte
	var e searchEvent
	var kind, text string
	for _, hit := range hits[page.Cursor:] {
		if row != hit.row {
			row = hit.row
			n := int(row.End - row.Start)
			buf = slices.Grow(buf[:0], n)[:n]
			if _, err := f.ReadAt(buf, row.Start); err != nil {
				return SearchPage{}, err
			}
			var header struct{ Type string }
			if err := json.Unmarshal(buf, &header); err != nil {
				return SearchPage{}, err
			}
			if err := e.decode(buf, header.Type); err != nil {
				return SearchPage{}, err
			}
			var body []byte
			kind, body = e.content()
			text = string(body)
		}
		if hit.end > len(text) || !strings.EqualFold(text[hit.start:hit.end], query) {
			return SearchPage{}, errors.New("session changed during search")
		}
		m := e.Fields.Pick("turn", "name")
		m["type"], m["text"] = kind, excerpt(text, hit.start, hit.end)
		page.Matches = append(page.Matches, m)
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
