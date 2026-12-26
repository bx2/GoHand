package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestSessionSearchAfterTrimAndCompaction(t *testing.T) {
	const detail = "retry_limit=37"
	a, requests := conversation(t, Item{"compaction": Item{"keep_recent_tokens": 2000}},
		[]Item{call("read", "cat report")}, []Item{say("read the report")},
		[]Item{say("recent response")}, []Item{say("summary without details")},
		[]Item{agentCall("session_search", "find", Item{"query": "retry_limit"})}, []Item{say("found it")})
	padding := strings.Repeat("-", 3000)
	if err := os.WriteFile(filepath.Join(a.Config.Dir, "report"), []byte(padding+detail+padding), 0600); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "read report")
	submit(t, a, strings.Repeat("recent ", 1500))
	if err := a.Trim(t.Context()); err != nil || strings.Contains(obj.Compact(a.items), detail) || !strings.Contains(obj.Compact(a.items), "characters trimmed") {
		t.Fatal("expected trim to remove the detail", err)
	}
	if err := a.Compact(t.Context()); err != nil || !strings.Contains(obj.Compact(a.items), "summary without details") {
		t.Fatal("expected compaction", err)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := New(s, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	submit(t, resumed, "recover the setting")
	if len(*requests) != 6 || strings.Contains(obj.Compact((*requests)[4]["input"]), detail) {
		t.Fatal("expected a search from compacted context")
	}
	for _, it := range (*requests)[5].Objects("input") {
		if model.AnswerID(it) == "find" {
			var page session.SearchPage
			if err := json.Unmarshal([]byte(it.String("output")), &page); err != nil || len(page.Matches) != 1 || !strings.Contains(page.Matches[0].String("text"), detail) {
				t.Fatal(it, err)
			}
			return
		}
	}
	t.Fatal("missing session_search result")
}

func TestSessionSearchArguments(t *testing.T) {
	a, _ := conversation(t, nil)
	for _, args := range []Item{{}, {"query": 1}, {"query": " "}, {"query": strings.Repeat("x", 201)}, {"query": "x", "session": "other"}, {"query": "x", "cursor": 0}, {"query": "x", "cursor": 1.5}} {
		if got := a.agentTool(t.Context(), "session_search", args); !strings.HasPrefix(got, "session_search:") {
			t.Fatalf("accepted %v: %s", args, got)
		}
	}
	if got := a.agentTool(t.Context(), "session_search", Item{"query": "missing"}); got != `{"matches":[]}` {
		t.Fatal(got)
	}
}
