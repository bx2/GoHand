package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"gohand/internal/obj"
)

func TestSearchCurrentBranch(t *testing.T) {
	s := newSession(t)
	for _, e := range []Event{
		{"type": "user", "text": "A[B] first", "attachments": []Event{{"image_url": "a[b] hidden"}}},
		{"type": "user", "queued": true, "text": "a[b] queued"},
		{"type": "user", "context_only": true, "text": "a[b] shared"},
		{"type": "assistant", "text": "a[b] answer"},
		{"type": "tool_call", "name": "bash", "args": Event{"command": "echo a[b]"}},
		{"type": "tool_result", "name": "bash", "result": "a[b] output"},
		{"type": "user", "text": "a[b] discarded"},
		{"type": "assistant", "text": "a[b] obsolete"},
		{"type": "rewind", "users": 1},
		{"type": "user", "text": "ab is not a literal match"},
		{"type": "reasoning", "text": "a[b] hidden"},
		{"type": "trace_request", "text": "a[b] hidden"},
		{"type": "tool_call", "name": "session_search", "args": Event{"query": "a[b]"}},
		{"type": "tool_result", "name": "session_search", "result": "a[b] hidden"},
	} {
		if err := appendEvent(s.File(HistoryFile), e); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.Search("a[b]", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user", "user", "shared", "assistant", "tool_call", "tool_result"}
	if len(page.Matches) != len(want) || page.Cursor != 0 || strings.Contains(obj.Compact(page), "hidden") {
		t.Fatal(page)
	}
	for i, m := range page.Matches {
		if m.String("type") != want[i] || !strings.Contains(strings.ToLower(m.String("text")), "a[b]") {
			t.Fatal(m)
		}
	}
}

func TestSearchJobResultsAtReceiptPosition(t *testing.T) {
	s := newSession(t)
	if err := appendEvent(s.File(HistoryFile),
		Event{"type": "tool_result", "id": "cmd", "job_id": "slow", "name": "bash", "turn": 1, "result": "hit pending"},
		Event{"type": "job_result", "id": "other", "job_id": "slow", "result": "hit wrong call"},
		Event{"type": "job_result", "id": "cmd", "job_id": "other", "result": "hit wrong job"},
		Event{"type": "job_result", "id": "cmd", "job_id": "fast", "result": "hit fast"},
		Event{"type": "assistant", "text": "hit middle"},
		Event{"type": "job_handoff", "id": "cmd", "job_id": "fast", "name": "parallel", "turn": 2},
		Event{"type": "job_result", "id": "cmd", "job_id": "slow", "turn": 3, "result": "HIT slow"},
	); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search("hit", 0)
	want := []Event{
		{"type": "tool_result", "name": "bash", "turn": 1, "text": "HIT slow"},
		{"type": "assistant", "text": "hit middle"},
		{"type": "tool_result", "name": "parallel", "turn": 2, "text": "hit fast"},
	}
	if err != nil || obj.Compact(page.Matches) != obj.Compact(want) {
		t.Fatal(page, err)
	}
}

func TestSearchRewindKeepsOnlySurvivingJobReceipts(t *testing.T) {
	s := newSession(t)
	if err := appendEvent(s.File(HistoryFile),
		Event{"type": "user", "text": "first"},
		Event{"type": "job_handoff", "id": "a", "job_id": "kept", "name": "bash"},
		Event{"type": "user", "text": "second"},
		Event{"type": "job_handoff", "id": "b", "job_id": "discarded"},
		Event{"type": "job_result", "id": "c", "job_id": "early", "result": "hit discarded"},
		Event{"type": "rewind", "users": 1},
		Event{"type": "job_handoff", "id": "c", "job_id": "early"},
		Event{"type": "job_result", "id": "b", "job_id": "discarded", "result": "hit orphan"},
		Event{"type": "job_result", "id": "a", "job_id": "kept", "result": "hit kept"},
	); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search("hit", 0)
	if err != nil || len(page.Matches) != 1 || page.Matches[0].String("text") != "hit kept" {
		t.Fatal(page, err)
	}
}

func TestSearchOlderPageAfterJobCompletion(t *testing.T) {
	s := newSession(t)
	if err := s.Append("tool_result", Event{"id": "cmd", "job_id": "j", "name": "bash", "result": "build pending"}); err != nil {
		t.Fatal(err)
	}
	for range searchPageSize {
		if err := s.Append("assistant", Event{"text": "build progress"}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.Search("build", 0)
	if err != nil || first.Cursor != 1 {
		t.Fatal(first, err)
	}
	if err := s.Append("job_result", Event{"id": "cmd", "job_id": "j", "result": "build complete"}); err != nil {
		t.Fatal(err)
	}
	older, err := s.Search("build", first.Cursor)
	if err != nil || len(older.Matches) != 1 || older.Matches[0].String("text") != "build complete" {
		t.Fatal(older, err)
	}
}

func TestSearchPagesWithinLongOutput(t *testing.T) {
	s := newSession(t)
	var output strings.Builder
	for i := range searchPageSize + 2 {
		fmt.Fprintf(&output, "%sΔοκιμή:%d", strings.Repeat("界", 1000), i)
	}
	if err := s.Append("tool_result", Event{"name": "bash", "result": output.String()}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search("δοκιμή", 0)
	if err != nil || len(page.Matches) != searchPageSize || page.Cursor != 2 {
		t.Fatal(page, err)
	}
	if err := s.Append("user", Event{"text": "δοκιμή again"}); err != nil {
		t.Fatal(err)
	}
	older, err := s.Search("δοκιμή", page.Cursor)
	if err != nil || len(older.Matches) != 2 || older.Cursor != 0 {
		t.Fatal(older, err)
	}
	for i, m := range append(older.Matches, page.Matches...) {
		text := m.String("text")
		if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 500 || !strings.Contains(text, fmt.Sprintf("Δοκιμή:%d", i)) {
			t.Fatal(text)
		}
	}
}

func TestSearchLiteralToolArguments(t *testing.T) {
	s := newSession(t)
	const detail = `export RETRY_LIMIT="37"
printf '%s\n' "$RETRY_LIMIT"`
	for name, args := range map[string]Event{
		"bash":         {"command": detail},
		"parallel":     {"commands": []Event{{"command": "true"}, {"command": detail}}},
		"send_message": {"id": "root", "message": detail},
	} {
		if err := s.Append("tool_call", Event{"name": name, "args": args}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.Search(detail, 0)
	if err != nil || len(page.Matches) != 3 {
		t.Fatal(page, err)
	}
	for _, m := range page.Matches {
		if !strings.Contains(m.String("text"), detail) {
			t.Fatal(m)
		}
	}
}

func TestSearchRewindAfterCursor(t *testing.T) {
	s := newSession(t)
	for _, e := range []Event{
		{"type": "user", "context_only": true, "text": "hit shared"},
		{"type": "user", "text": "no match"},
		{"type": "user", "queued": true, "text": "hit queued"},
		{"type": "user", "text": "hit discarded"},
		{"type": "assistant", "text": "hit discarded too"},
	} {
		if err := appendEvent(s.File(HistoryFile), e); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.Search("hit", 3)
	if err != nil || len(page.Matches) != 3 || page.Matches[2].String("text") != "hit discarded" {
		t.Fatal(page, err)
	}

	// A cursor can be reached before a later rewind replaces its last hit.
	// Include CRLF, a torn row, an escaped type and a valid unterminated row.
	f, err := os.OpenFile(s.File(HistoryFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(strings.Join([]string{
		`{"type":"\u0072ewind","users":1}`,
		`{"type":"fork"}`,
		`{"type":"user","text":"hit intermediate"}`,
		`{"type":"rewind","users":-1}`,
		`{"type":"rewind","users":1}`,
		`{"type":"assistant","text":"hit torn`,
		`{"type":"user","turn":0,"name":null,"text":"HIT kept"}`,
	}, "\r\n"))
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	page, err = s.Search("hit", 3)
	if err != nil || obj.Compact(page) != `{"matches":[{"text":"hit shared","type":"shared"},{"text":"hit queued","type":"user"},{"name":null,"text":"HIT kept","turn":0,"type":"user"}]}` {
		t.Fatal(page, err)
	}
}

func TestSearchUnicodeFoldAndLargeRows(t *testing.T) {
	s := newSession(t)
	padding := strings.Repeat("界", 30000)
	if err := appendEvent(s.File(HistoryFile),
		Event{"type": "trace_request", "text": "skipped" + padding},
		Event{"type": "tool_result", "name": "bash", "result": padding + "ſK" + strings.Repeat("界", 198) + "Sk"},
	); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"sk", "ſK"} {
		page, err := s.Search(query, 0)
		if err != nil || len(page.Matches) != 2 || page.Cursor != 0 {
			t.Fatal(page, err)
		}
		if got := page.Matches[1].String("text"); got != "…"+strings.Repeat("界", 40)+"ſK"+strings.Repeat("界", 198)+"Sk" {
			t.Fatal(got)
		}
	}
}

func TestSearchToolResultDecoding(t *testing.T) {
	s := newSession(t)
	rows := []string{
		`{"type":"tool_result","result":"needle","invalid":1e9999}`,
		`{"type":"tool_result","result":"needle","type":null}`,
		`{"type":"tool_result","Result":"needle"}`,
		`{"type":"tool_result","result":"needle","result":null}`,
		`{"type":"tool_result","TYPE":"assistant","turn":7,"name":"bash","res\u0075lt":"N\u0045EDLE\nkept"}`,
		`{"type":"tool_result","name":"bash"}`,
		`{"type":"tool_result","result":"needle only"}`,
	}
	if err := os.WriteFile(s.File(HistoryFile), []byte(strings.Join(rows, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search("needle", 0)
	if err != nil || len(page.Matches) != 2 || page.Matches[0].String("text") != "NEEDLE\nkept" ||
		obj.Compact(page.Matches[1]) != `{"text":"needle only","type":"tool_result"}` {
		t.Fatal(page, err)
	}
}

func TestSearchUsesVisibleEventType(t *testing.T) {
	s := newSession(t)
	// The timeline header is case-insensitive, but the visible event and
	// therefore the searched content use the exact lowercase key.
	rows := []string{
		`{"type":"tool_result","TYPE":"shell","result":"needle"}`,
		`{"type":"user","TYPE":"reasoning","text":"needle"}`,
		`{"type":"tool_result","TYPE":"finish","result":"needle hidden"}`,
		`{"type":"tool_result","TYPE":"trace_request","result":"needle hidden"}`,
		`{"type":"tool_call","TYPE":"finish","name":"bash","turn":7,"args":{"command":"needle hidden"}}`,
		`{"type":"tool_call","TYPE":"finish","outcome":"interrupted"}`,
	}
	if err := os.WriteFile(s.File(HistoryFile), []byte(strings.Join(rows, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search("needle", 0)
	if err != nil || len(page.Matches) != 2 || page.Matches[0].String("type") != "tool_result" || page.Matches[1].String("type") != "user" {
		t.Fatal(page, err)
	}
	page, err = s.Search("map[]", 0)
	if err != nil || obj.Compact(page) != `{"matches":[{"text":" map[]","type":"tool_call"}]}` {
		t.Fatal(page, err)
	}
}

func TestSearchPagesAfterChanges(t *testing.T) {
	s := newSession(t)
	add := func(kind string, fields Event) {
		t.Helper()
		if err := s.Append(kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	for i := range searchPageSize + 2 {
		add("user", Event{"text": fmt.Sprintf("match %d", i)})
	}
	first, err := s.Search("match", 0)
	if err != nil || first.Cursor != 2 {
		t.Fatal(first, err)
	}
	check := func(want string) {
		t.Helper()
		page, err := s.Search("match", first.Cursor)
		if err != nil || page.Cursor != 0 || len(page.Matches) != 2 || page.Matches[1].String("text") != want {
			t.Fatal(page, err)
		}
	}
	add("tool_result", Event{"name": "session_search", "result": obj.Compact(first)})
	add("user", Event{"text": "match appended"})
	check("match 1")
	add("rewind", Event{"users": 1})
	add("user", Event{"text": "match replacement"})
	check("match replacement")
	path := s.File(HistoryFile)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	add("user", Event{"text": "match " + strings.Repeat("x", 4096)})
	add("user", Event{"text": "match new log"})
	check("match new log")
}

func TestSearchCachedPageDoesNotRewriteIndex(t *testing.T) {
	s, err := Open(newSession(t).Path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range searchPageSize + 1 {
		if err := s.Append("assistant", Event{"text": fmt.Sprintf("match %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.Search("match", 0)
	if err != nil || first.Cursor != 1 {
		t.Fatal(first, err)
	}
	before, err := os.Stat(s.File(indexFile))
	if err != nil {
		t.Fatal(err)
	}
	// The agent appends tool events without refreshing its session mid-turn.
	if err := appendEvent(s.File(HistoryFile),
		s.record("tool_result", Event{"name": "session_search", "result": obj.Compact(first)}),
		s.record("tool_call", Event{"name": "session_search", "args": Event{"query": "match", "cursor": first.Cursor}}),
	); err != nil {
		t.Fatal(err)
	}
	older, err := s.Search("match", first.Cursor)
	if err != nil || len(older.Matches) != 1 || older.Matches[0].String("text") != "match 0" {
		t.Fatal(older, err)
	}
	after, err := os.Stat(s.File(indexFile))
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("cached search page replaced the history index", err)
	}
}

func TestSearchConcurrentPages(t *testing.T) {
	var readers sync.WaitGroup
	for _, label := range []string{"first", "second"} {
		s := newSession(t)
		for range searchPageSize + 1 {
			if err := s.Append("user", Event{"text": "hit " + label}); err != nil {
				t.Fatal(err)
			}
		}
		readers.Go(func() {
			for range 5 {
				page, err := s.Search("hit", 0)
				if err != nil || page.Cursor != 1 {
					t.Error(page, err)
					return
				}
				older, err := s.Search("hit", page.Cursor)
				if err != nil || len(older.Matches) != 1 || older.Matches[0].String("text") != "hit "+label {
					t.Error(older, err)
					return
				}
			}
		})
	}
	readers.Wait()
}

func BenchmarkSearch(b *testing.B) {
	s := Session{Path: b.TempDir()}
	s.ID = filepath.Base(s.Path)
	if err := s.Append("session", Event{"id": s.ID}); err != nil {
		b.Fatal(err)
	}
	output := "needle " + strings.Repeat("sample output. ", 681) + "\n[exit 0]"
	for range 1000 {
		if err := s.Append("tool_result", Event{"name": "bash", "result": output}); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := s.Timeline(); err != nil { // warm the session metadata
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		cursor int
		paged  bool
	}{{"newest", 0, false}, {"previous", 992, false}, {"oldest", 8, false}, {"paginated", 992, true}} {
		b.Run(tc.name, func(b *testing.B) {
			// Use a distinct query for cold cursors, independent of benchmark order.
			query := "eedle"
			if tc.cursor == 0 || tc.paged {
				query = "needle"
			}
			if tc.paged {
				if _, err := s.Search(query, 0); err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				page, err := s.Search(query, tc.cursor)
				if err != nil || len(page.Matches) != searchPageSize {
					b.Fatal(page, err)
				}
			}
		})
	}
}
