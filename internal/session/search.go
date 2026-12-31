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
	maxSavedHits   = 4096 // 160 KiB on 64-bit systems, plus completed job spans
)

type SearchPage struct {
	Matches []Event `json:"matches"`
	Cursor  int     `json:"cursor,omitempty"`
}

type searchRow struct {
	span
	result *span // completed background output at a separate file position
}

type searchHit struct {
	row        searchRow
	start, end int
}

type searchJob struct {
	before int // number of ordinary hits preceding the receipt
	row    searchRow
}

type searchTurn struct{ hits, jobs int }

type searchScan struct {
	pattern    *regexp.Regexp
	asciiQuery []byte
	event      searchEvent
	cursor     int
	hits       []searchHit
	turns      []searchTurn
	jobs       []searchJob
	pending    jobPairs[span]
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
	// Job completions can replace earlier receipts in the cached prefix.
	if _, err := f.ReadAt(tail, m.prefix.Offset); err != nil ||
		mayContainJSON(tail, `"rewind"`) || mayContainJSON(tail, `"job_result"`) {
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
	return q.mergeJobs(f)
}

// A completion replaces the receipt, even across a turn boundary. Defer
// only those rows, so a pending receipt never consumes the search cursor.
func (q *searchScan) mergeJobs(f *os.File) error {
	if len(q.jobs) == 0 {
		return nil
	}
	hits := q.hits
	q.hits = make([]searchHit, 0, len(hits))
	start := 0
	for _, job := range q.jobs {
		q.hits = append(q.hits, hits[start:job.before]...)
		start = job.before
		if q.cursor > 0 && len(q.hits) >= q.cursor {
			q.hits = q.hits[:q.cursor]
			return nil
		}
		if err := q.event.read(f, job.row); err != nil {
			return err
		}
		_, text := q.event.content()
		q.match(job.row, text)
	}
	q.hits = append(q.hits, hits[start:]...)
	if q.cursor > 0 && len(q.hits) > q.cursor {
		q.hits = q.hits[:q.cursor]
	}
	return nil
}

// Keep the exact map keys and value types of an Event, but unquote the
// largest field into reusable scratch space rather than a new string.
type searchEvent struct {
	Fields Event        `json:",embed"`
	Result searchOutput `json:"result,case:strict"`
	buf    []byte
}

func (e *searchEvent) decode(line []byte, kind string) error {
	clear(e.Fields)
	e.Result = e.Result[:0]
	// Direct map decoding avoids per-field reflection on ordinary messages.
	var dest any = &e.Fields
	if kind != "finish" && mayContainJSON(line, `"result"`) {
		dest = e
	}
	if err := json.Unmarshal(line, dest); err != nil {
		return err
	}
	if (kind == "tool_result" || kind == "job_handoff") && e.Fields.String("job_id") != "" {
		e.Fields["type"] = "tool_result"
	}
	if kind == "finish" {
		e.Fields = e.Fields.Pick("type", "outcome", "timestamp", "summary")
	}
	return nil
}

func (e *searchEvent) read(f *os.File, row searchRow) error {
	load := func(pos span) error {
		n := int(pos.End - pos.Start)
		e.buf = slices.Grow(e.buf[:0], n)[:n]
		_, err := f.ReadAt(e.buf, pos.Start)
		return err
	}
	if err := load(row.span); err != nil {
		return err
	}
	var header struct{ Type string }
	if err := json.Unmarshal(e.buf, &header); err != nil {
		return err
	}
	if err := e.decode(e.buf, header.Type); err != nil || row.result == nil {
		return err
	}
	// Keep the receipt's metadata and read only the completed output.
	if err := load(*row.result); err != nil {
		return err
	}
	var done struct {
		Result searchOutput `json:"result,case:strict"`
	}
	done.Result = e.Result[:0]
	if err := json.Unmarshal(e.buf, &done); err != nil {
		return err
	}
	e.Result = done.Result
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
	// Rewinds and late completions can affect rows before the cursor.
	full := q.cursor > 0 && len(q.hits) == q.cursor
	if full && !mayContainJSON(line, `"rewind"`) && (len(q.pending) == 0 || !mayContainJSON(line, `"job_id"`)) {
		return
	}
	var header timelineRecord
	if json.Unmarshal(line, &header) != nil {
		return
	}
	if header.Type == "rewind" {
		if i := header.Users; i >= 0 && i < len(q.turns) {
			at := q.turns[i]
			q.hits = q.hits[:at.hits]
			q.jobs = q.jobs[:at.jobs]
			q.pending.rewind(at.jobs)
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
	case "reminder_start", "user", "assistant", "reasoning", "tool_call", "tool_result", "job_handoff", "job_result",
		"context_edit", "interrupt", "compaction", "shell":
	default:
		return
	}
	if q.event.decode(line, header.Type) != nil {
		return
	}
	e := q.event.Fields
	switch {
	case header.Type == "job_result":
		if e["type"] != "job_result" || e.String("job_id") == "" || len(q.event.Result) == 0 {
			return
		}
	case (header.Type == "tool_result" || header.Type == "job_handoff") && e.String("job_id") != "":
		q.jobs = append(q.jobs, searchJob{len(q.hits), searchRow{span: row}})
	default:
		if full {
			return
		}
		if header.Type == "user" && !header.Queued && !header.ContextOnly {
			q.turns = append(q.turns, searchTurn{len(q.hits), len(q.jobs)})
		}
		_, text := q.event.content()
		q.match(searchRow{span: row}, text)
		return
	}
	if j, ok := q.pending.pair(e, len(q.jobs)-1, row); ok {
		q.jobs[j.pos].row.result = &j.result
	}
}

func (q *searchScan) match(row searchRow, text []byte) {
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
	var row searchRow
	var e searchEvent
	var kind, text string
	for _, hit := range hits[page.Cursor:] {
		if row != hit.row {
			row = hit.row
			if err := e.read(f, row); err != nil {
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
