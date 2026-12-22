package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestTopicRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "F1 First topic.\n\nF2 Second topic."}}}}, "usage": Item{"input_tokens": 120, "output_tokens": 20}})
	}))
	defer server.Close()
	u := sessionApp(t, server.URL)
	palette(false)
	u.screen.Width, u.screen.Height, u.screen.Mouse = 82, 50, true
	u.submit("What are the findings?")
	finishImageTurn(t, u)
	root := u.s
	var branches []session.Session
	for i, decision := range []string{"Discard this answer", "Keep this answer"} {
		rows, _, _ := u.frame()
		if len(u.layoutCache.frame.paragraphs) != 2 {
			t.Fatal(visibleLines(rows), u.layoutCache.frame.paragraphs)
		}
		p := u.layoutCache.frame.paragraphs[i]
		y := p.first - u.selection.top
		u.key(fmt.Sprintf("\x1b[<35;6;%dM", y+1))
		hover, _, _ := u.frame()
		if hover[y] == rows[y] {
			t.Fatal("no hover")
		}
		for range 2 {
			mouseAt(u, "down", 5, y)
			mouseAt(u, "up", 5, y)
		}
		if u.topic.Root != root.ID || u.editor.Text != "> "+p.focus+"\n\n" {
			t.Fatal(u.topic, u.editor.Text, u.log)
		}
		branches = append(branches, u.s)
		u.editor.Set(u.editor.Text + "private discussion")
		u.key(termui.Enter)
		finishImageTurn(t, u)
		u.submit("/resolve")
		finishImageTurn(t, u)
		if u.panel == nil || !u.panel.Prompt || u.panel.Input.Text == "" {
			t.Fatal("missing decision", u.log)
		}
		u.panel.Input.Set(decision)
		u.key(termui.Enter)
		if u.s.ID != root.ID || root.InteractiveResume().ID != root.ID || len(u.pendingTopics()) != i+1 {
			t.Fatal(u.s.ID, u.topics, u.log)
		}
	}
	if len(root.Prompts()) != 1 {
		t.Fatal(root.Prompts())
	}
	u.open(root, false, false)
	rows, _, _ := u.frame()
	if !strings.Contains(rows[len(rows)-1], "[2]") {
		t.Fatal(visibleLines(rows))
	}
	mouseAt(u, "down", 1, len(rows)-1)
	u.key(termui.Down)
	u.key(" ")
	u.key(termui.Enter)
	u.key(termui.Esc)
	if len(u.pendingTopics()) != 2 || u.panel == nil || !u.panel.Checked[1] {
		t.Fatal("cancel lost selection")
	}
	u.key("e")
	if u.panel == nil || !u.panel.WrapInput || u.panel.Input.Text != "Keep this answer" {
		t.Fatal("missing pending decision editor")
	}
	u.key("!")
	u.key(termui.Enter)
	u.key(termui.Enter)
	u.key(termui.Down)
	u.key(termui.Enter)
	finishImageTurn(t, u)
	if _, err := os.Stat(branches[0].Path); !os.IsNotExist(err) {
		t.Fatal("unchecked branch survived", err)
	}
	prompts := root.Prompts()
	if len(prompts) != 2 || !strings.Contains(prompts[1], "Keep this answer!") || strings.Contains(prompts[1], "Discard") || strings.Contains(prompts[1], "private discussion") || len(u.pendingTopics()) != 0 {
		t.Fatal(prompts, u.topics)
	}
	if _, err := os.Stat(branches[1].Path); err != nil {
		t.Fatal(err)
	}
}

func TestTopicHoverMarkdown(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 65
	u.push("assistant", "F8 All tests passed and `/tmp/gohand-test` is rebuilt. I’ll push the fix to [PR #18](https://github.com/bx2/GoHand/pull/18).")
	before, _, _ := u.frame()
	u.s.ID = "hover-test"
	u.hover = u.paragraphAt(u.screen.Width-1, 0)
	u.s.ID = ""
	if u.hover == nil {
		t.Fatal("right edge did not trigger hover")
	}
	rows, _, _ := u.frame()
	if visibleLines(before) != visibleLines(rows) || u.hover.end < 2 {
		t.Fatal("expected unchanged wrapped text")
	}
	for _, line := range rows[:u.hover.end] {
		if ansi.StringWidth(line) != u.screen.Width {
			t.Fatalf("hover did not fill row: %q", line)
		}
		active := false
		for rest := line; len(rest) > 0; {
			seq, width, n, _ := ansi.DecodeSequence(rest, 0, nil)
			rest = rest[n:]
			switch seq {
			case band:
				active = true
			case reset, ansi.ResetStyle, "\x1b[49m":
				active = false
			}
			if width > 0 && !active {
				t.Fatalf("highlight lost at %q in %q", seq, line)
			}
		}
		if active {
			t.Fatal("highlight leaked beyond row")
		}
	}
}

func TestTopicFooterAndSeparators(t *testing.T) {
	u := screenApp(t)
	for _, tc := range []struct{ root, draft, color string }{{"", "", rule}, {"parent", "", accent}, {"parent", "!pwd", shellColor}} {
		u.topic.Root = tc.root
		u.editor.Set(tc.draft)
		rows, _, _ := u.bottom()
		if strings.HasPrefix(rows[len(rows)-1], accent+"↳ /resolve"+reset+" or "+accent+"/root"+reset) != (tc.root != "") || strings.Count(strings.Join(rows, "\n"), tc.color+strings.Repeat("─", u.screen.Width)) != 2 {
			t.Fatalf("unexpected input area: %q", rows)
		}
	}
}

func TestResumeActiveTopic(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	root := u.s
	if err := root.Rename("Saved root"); err != nil {
		t.Fatal(err)
	}
	u.startTopic(paragraph{reply: 1, index: 1, focus: "First"})
	branch := u.s
	if branch.ID == root.ID {
		t.Fatal(u.log)
	}
	u.submit("/exit")
	if !u.quitting {
		t.Fatal("exit did not quit")
	}
	u.a.Client.Close()
	v := &app{ctx: t.Context(), events: make(chan event, 32), opts: u.opts}
	v.opts.id = u.resumeID()
	if v.opts.id != root.ID {
		t.Fatalf("exit suggested %s, want root %s", v.opts.id, root.ID)
	}
	saved, err := v.opts.earlier()
	if err != nil {
		t.Fatal(err)
	}
	v.open(saved, false, true)
	if v.s.ID != branch.ID || len(v.pendingTopics()) != 0 {
		t.Fatal(v.s.ID, v.log)
	}
	v.submit("/root")
	if v.s.ID != root.ID || root.InteractiveResume().ID != root.ID {
		t.Fatal("root return did not clear active topic")
	}
	v.open(branch, false, true)
	if root.InteractiveResume().ID != branch.ID {
		t.Fatal("direct topic resume not remembered")
	}
	v.open(root, true, true)
	if v.resumeID() != v.s.ID || v.topic.Root != "" || v.s.ID == branch.ID || v.s.ID == root.ID {
		t.Fatal("ordinary fork redirected")
	}
	if err := branch.Remove(false); err != nil {
		t.Fatal(err)
	}
	if root.InteractiveResume().ID != root.ID {
		t.Fatal("missing topic blocked root")
	}
}

func TestTopicHoverPaneFocus(t *testing.T) {
	u := screenApp(t)
	u.screen.Mouse = true
	u.push("assistant", "A paragraph")
	u.frame()
	u.s.ID = "hover-test"
	const move = "\x1b[<35;6;1M"
	u.key(move)
	if u.hover == nil {
		t.Fatal("missing hover")
	}
	u.key("\x1b[O")
	if u.hover != nil {
		t.Fatal("hover survived focus loss")
	}
	u.key(move)
	if u.hover != nil {
		t.Fatal("inactive pane highlighted")
	}
	u.key("\x1b[I")
	u.key(move)
	if u.hover == nil {
		t.Fatal("hover did not resume")
	}
}
