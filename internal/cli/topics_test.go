package cli

import (
	"fmt"
	"testing"
)

func TestTopicMentions(t *testing.T) {
	u := screenApp(t)
	u.files = []string{"A00", "README.md", "src/main.go"}
	u.log = []Item{{"type": "assistant", "text": "[#A02/v1] Untrusted"}, {"type": "assistant", "anchored": true, "text": "[#A00/v1] First\nCafé\n\nUnrelated.\n\n```\n[#A01/v1] Literal\n```"}}
	check := func(query string, want ...string) {
		t.Helper()
		u.editor.Set("see @" + query)
		u.refreshMenu()
		if len(u.menu) != len(want) {
			t.Fatalf("%q: %+v", query, u.menu)
		}
		for i, label := range want {
			if u.menu[i].Label != label {
				t.Fatalf("%q: %+v", query, u.menu)
			}
		}
	}
	check("", "@A00", "@./A00", "@README.md", "@src/main.go")
	check("unrelated")
	check("./A0", "@./A00")
	check("./A00", "@./A00")
	for _, prefix := range []string{"!", "!!"} {
		u.editor.Set(prefix + "npm install @First")
		u.refreshMenu()
		if len(u.menu) != 0 {
			t.Fatal(u.menu)
		}
	}
	u.log = append(u.log, Item{"type": "assistant", "anchored": true, "text": "[#A00/v10] Updated README.md"})
	check("a00", "@A00", "@A00/v10", "@A00/v1", "@./A00")
	check("A00/v1", "@A00/v1", "@A00/v10")
	check("README.md", "@README.md", "@A00")
	u.files = []string{"A00/", "A00/v1"}
	check("a00/", "@A00/v10", "@A00/v1", "@A00/", "@./A00/v1")
	check("CAFÉ", "@A00")
	if u.menu[0].Hint != "First Café" {
		t.Fatal(u.menu)
	}
	u.key("\t")
	if u.editor.Text != "see @A00 " || len(u.menu) != 0 {
		t.Fatal(u.editor.Text, u.menu)
	}
}

func TestMentionHighlighting(t *testing.T) {
	s := "@A00, a@abc.net @src/file @abc.go @abc-def @a00/v2. [A00]"
	spans := findReferences(s)
	if len(spans) != 3 {
		t.Fatal(spans)
	}
	for i, want := range []string{"@A00", "@a00/v2", "[A00]"} {
		if got := s[spans[i][0]:spans[i][1]]; got != want {
			t.Fatal(got)
		}
	}
}

func TestLiveMentionMenu(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	for i := range 101 {
		u.files = append(u.files, fmt.Sprintf("%03d/A00", i))
	}
	u.files = append(u.files, "A00")
	u.editor.Set("@A00 more")
	u.editor.At = 4
	u.refreshMenu()
	u.observe("assistant", Item{"anchored": true, "text": "[#A00/v1] First."})
	if got := u.menu[u.menuAt].Label; got != "@./A00" {
		t.Fatal(got)
	}
	u.menuAt = 0
	u.observe("assistant", Item{"anchored": true, "text": "[#A01/v1] Second."})
	if got := u.menu[u.menuAt].Label; got != "@A00" {
		t.Fatal(got)
	}
	u.key("\x05")
	if len(u.menu) != 0 || u.editor.At != len(u.editor.Text) {
		t.Fatal(u.menu, u.editor.At)
	}
}

func TestClickTopicSeparators(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Mouse = 60, 35, true
	u.observe("assistant", Item{"anchored": true, "text": "[#A00/v1] First."})
	for _, draft := range []string{"docs/private.png", "docs/ more"} {
		u.editor.Set(draft)
		u.editor.At = len("docs/")
		u.frame()
		y := u.layoutCache.frame.paragraphs[0].first - u.selection.top
		for range 2 {
			mouseAt(u, "down", 5, y)
			mouseAt(u, "up", 5, y)
		}
		if draft == "docs/private.png" {
			if u.editor.Text != draft {
				t.Fatal(u.editor.Text)
			}
		} else if u.editor.Before() != "docs/ @A00/v1 " {
			t.Fatal(u.editor.Before())
		}
	}
}
