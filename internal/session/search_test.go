package session

import (
	"fmt"
	"strings"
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
