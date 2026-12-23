package cli

import (
	"strings"
	"testing"
)

func TestTrimEventLabels(t *testing.T) {
	t.Run("trim", func(t *testing.T) {
		u := screenApp(t)
		t.Setenv("GOHAND_HOME", t.TempDir())
		u.observe("compaction_start", Item{"method": "trim", "tokens_before": 9000})
		if u.activity != "Trimming older tool results…" {
			t.Fatal(u.activity)
		}
		u.observe("compaction", Item{"method": "trim", "tokens_before": 9000, "estimated_tokens_after": 3000})
		found := false
		for _, line := range strings.Split(visibleLines(u.conversation()), "\n") {
			if strings.Index(line, "Trimmed older tool results") >= 0 && strings.Index(line, count(9000)+" ") >= 0 && strings.Index(line, count(3000)+" tokens") >= 0 {
				found = true
			}
		}
		if !found {
			t.Fatal(visibleLines(u.conversation()))
		}
		u.observe("compaction_failed", Item{"method": "trim", "error": "nothing to trim"})
		if got := visibleLines(u.conversation()); !strings.Contains(got, "Could not trim: nothing to trim") {
			t.Fatal(got)
		}
	})
	t.Run("summary default", func(t *testing.T) {
		u := screenApp(t)
		t.Setenv("GOHAND_HOME", t.TempDir())
		u.observe("compaction_start", nil)
		if u.activity != "Summarizing earlier messages…" {
			t.Fatal(u.activity)
		}
		u.observe("compaction", Item{"estimated_tokens_after": 3000})
		found := false
		for _, line := range strings.Split(visibleLines(u.conversation()), "\n") {
			if strings.Index(line, "Summarized earlier messages") >= 0 && strings.Index(line, count(3000)+" tokens") >= 0 {
				found = true
			}
		}
		if !found {
			t.Fatal(visibleLines(u.conversation()))
		}
		u.observe("compaction_failed", nil)
		if got := visibleLines(u.conversation()); !strings.Contains(got, "Could not summarize:") {
			t.Fatal(got)
		}
	})
}
