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
	for _, part := range []string{body[:2048], body[2048:2049], body[2049:]} {
		u.observe("text", Item{"delta": part})
		if rows := u.conversation(); !strings.Contains(rows[0], bold+"hello") {
			t.Fatalf("lost first paragraph formatting at %d bytes: %q", len(u.live), rows[0])
		}
	}
	live := visibleLines(u.conversation())
	if !strings.Contains(live, "end") || strings.Contains(live, "title") || strings.Contains(live, "**") || strings.Count(live, "hello") != 200 {
		t.Fatal("invalid or unformatted preview")
	}
	u.observe("assistant", Item{"text": body})
	if visibleLines(u.conversation()) != live {
		t.Fatal("long reply changed at the end of the stream")
	}
}
