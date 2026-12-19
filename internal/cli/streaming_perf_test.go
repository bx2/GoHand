package cli

import (
	"strings"
	"testing"
)

func TestStreamBoundaries(t *testing.T) {
	u := screenApp(t)
	for range 2 {
		u.observe("model_call", nil)
		for _, s := range []string{"*", "*test", "*", "*more"} {
			u.observe("reasoning", Item{"delta": s})
		}
		if u.activity != "test" || u.reasoning != "**test**more" {
			t.Fatal(u.activity, u.reasoning)
		}
		u.observe("text", Item{"delta": "part"})
		u.observe("retry", Item{})
		u.observe("text", Item{"delta": "new"})
		if u.live != "new" {
			t.Fatal(u.live)
		}
	}
}
func TestLargeLiveMarkdownFinalizes(t *testing.T) {
	u := screenApp(t)
	body := strings.Repeat("**hello**\n\n", 200) + "\x1b]0;title\x07end"
	u.observe("text", Item{"delta": body})
	live := visibleLines(u.conversation())
	if !strings.Contains(live, "end") || strings.Contains(live, "title") {
		t.Fatal("invalid preview")
	}
	u.observe("assistant", Item{"text": body})
	if strings.Contains(visibleLines(u.conversation()), "**") {
		t.Fatal("preview persisted")
	}
}
