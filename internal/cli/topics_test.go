package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/session"
	"gohand/internal/termui"
)

func topicApp(t *testing.T) *app {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "F1 First topic.\n\nF2 Second topic."}}}}, "usage": Item{"input_tokens": 120, "output_tokens": 20}})
	}))
	t.Cleanup(server.Close)
	u := sessionApp(t, server.URL)
	palette(false)
	u.screen.Width, u.screen.Height, u.screen.Mouse = 82, 50, true
	u.submit("What are the findings?")
	finishImageTurn(t, u)
	return u
}

func doubleClickTopic(t *testing.T, u *app, index int) {
	t.Helper()
	rows, _, _ := u.frame()
	p := u.layoutCache.frame.paragraphs[index]
	x, y := u.folds.left+5, u.folds.top+p.first-u.selection.top
	u.key(fmt.Sprintf("\x1b[<35;%d;%dM", x+1, y+1))
	hover, _, _ := u.frame()
	if hover[y] == rows[y] {
		t.Fatalf("no hover for %q at %d,%d\n%s", p.focus, x, y, visibleLines(rows))
	}
	parent := u.s.ID
	for range 2 {
		mouseAt(u, "down", x, y)
		mouseAt(u, "up", x, y)
	}
	if u.s.ID == parent {
		t.Fatal("did not open topic", u.log)
	}
}

func TestTopicAccordion(t *testing.T) {
	u := topicApp(t)
	root := u.s
	u.editor.Set("root draft " + u.bindImage("root-image"))
	u.key(termui.Paste + strings.Repeat("long paste", 200))
	rootDraft := u.editor.Text
	doubleClickTopic(t, u, 0)
	first := u.s
	if len(u.tree) != 2 || u.active != 1 || u.editor.Text != "> F1 First topic.\n\n" || len(u.images) != 0 {
		t.Fatal(u.tree, u.editor.Text)
	}
	u.editor.Insert("private discussion")
	u.key(termui.Enter)
	finishImageTurn(t, u)
	u.editor.Set("first draft")
	doubleClickTopic(t, u, 3)
	leaf := u.s
	u.editor.Insert("leaf draft")
	rows, x, _ := u.frame()
	if u.active != 2 || x < u.folds.left || !strings.Contains(visibleLines(rows), "●") || !strings.Contains(visibleLines(rows), "○") {
		t.Fatal(visibleLines(rows))
	}
	mouseAt(u, "down", 0, 0)
	if u.s.ID != root.ID || u.editor.Text != rootDraft || u.images["[Image #1]"] != "root-image" || !strings.Contains(u.expandPastes(rootDraft), "long paste") {
		t.Fatal(u.s.ID, u.editor.Text, u.images)
	}
	doubleClickTopic(t, u, 1)
	rows, _, _ = u.frame()
	if len(u.tree) != 4 || u.active != 1 || u.tree[2].Session.ID != first.ID || u.tree[3].Session.ID != leaf.ID || u.tree[3].Parent != 2 || !strings.Contains(ansi.Strip(rows[1]), "───") {
		t.Fatal(visibleLines(rows))
	}
	mouseAt(u, "down", u.screen.Width-1, 4)
	if u.s.ID != leaf.ID || !strings.HasSuffix(u.editor.Text, "leaf draft") {
		t.Fatal(u.s.ID, u.editor.Text)
	}
	u.key("\x1b[1;2D")
	if u.s.ID != first.ID || u.editor.Text != "first draft" {
		t.Fatal(u.s.ID, u.editor.Text)
	}
	u.frame()
	mouseAt(u, "down", 0, 0)
	doubleClickTopic(t, u, 0)
	if u.s.ID != first.ID || u.editor.Text != "first draft" || len(root.Prompts()) != 1 || len(u.tree) != 4 {
		t.Fatal(u.s.ID, u.editor.Text, root.Prompts())
	}
	for _, cmd := range []string{"/resolve", "/root", "/reconcile"} {
		if u.slash(cmd, "") {
			t.Fatalf("old command %s still registered", cmd)
		}
	}
}

func TestTopicDotJumpAndScroll(t *testing.T) {
	u := topicApp(t)
	root := u.s
	for i := range 6 {
		u.submit(fmt.Sprintf("Follow up %d", i))
		finishImageTurn(t, u)
	}
	u.screen.Height = 23
	u.scroll = 8
	u.frame()
	top := u.selection.top
	u.startTopic(u.layoutCache.frame.paragraphs[0])
	u.frame()
	mouseAt(u, "down", 1, 0)
	u.frame()
	if u.s.ID != root.ID || u.selection.top != top {
		t.Fatal("scroll changed", u.selection.top, top)
	}
	for _, want := range []int{1, 2, 4} {
		u.key("\x1b[1;2C")
		u.frame()
		found := false
		for at, dot := range u.folds.dots {
			if dot.position.message != want {
				continue
			}
			mouseAt(u, "down", at.col, at.row)
			rows, _, _ := u.frame()
			if u.s.ID != root.ID || u.selection.top != u.layoutCache.frame.messages[want-1] {
				t.Fatalf("dot %d: %s", want, visibleLines(rows))
			}
			found = true
			break
		}
		if !found {
			t.Fatalf("missing dot %d", want)
		}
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
	if v.s.ID != branch.ID || len(v.tree) != 2 {
		t.Fatal(v.s.ID, v.log)
	}
	v.focusTopic(0, nil)
	if v.s.ID != root.ID || root.InteractiveResume(root.TopicTree()).ID != root.ID {
		t.Fatal("root return did not clear active topic")
	}
	v.open(branch, false, true)
	if root.InteractiveResume(root.TopicTree()).ID != branch.ID {
		t.Fatal("direct topic resume not remembered")
	}
	v.open(root, true, true)
	if v.resumeID() != v.s.ID || len(v.tree) != 0 || v.s.ID == branch.ID || v.s.ID == root.ID {
		t.Fatal("ordinary fork redirected")
	}
	if err := branch.Remove(false); err != nil {
		t.Fatal(err)
	}
	if root.InteractiveResume(root.TopicTree()).ID != root.ID {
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

func TestTopicWindow(t *testing.T) {
	u := screenApp(t)
	u.views = map[string]*topicView{}
	for i := range 10 {
		id := fmt.Sprint(i)
		u.tree = append(u.tree, session.TopicNode{Session: session.Session{ID: id}, Parent: i - 1, Link: session.Topic{Focus: "長い topic title"}})
		u.views[id] = &topicView{dots: []topicDot{{position: topicPosition{link: session.Topic{Branch: fmt.Sprint(i + 1)}}}}}
	}
	u.push("assistant", "A very long line with a [link](https://example.com) to wrap.")
	u.editor.Set("Draft 界")
	for _, size := range [][2]int{{10, 5}, {19, 10}, {26, 17}, {54, 25}, {127, 36}} {
		u.screen.Width, u.screen.Height = size[0], size[1]
		for i := range u.tree {
			u.active = i
			rows, x, y := u.frame()
			g := u.pane()
			if len(rows) != size[1] || x < g.left || x >= g.left+g.width || y >= size[1] {
				t.Fatalf("cursor %d,%d for %v", x, y, g)
			}
			if size[0] >= 20 && (i > 0 && g.first >= i || i < len(u.tree)-1 && g.end <= i+1) {
				t.Fatalf("neighbor unreachable: %d %v", i, g)
			}
			for _, r := range rows {
				if ansi.StringWidth(r) > size[0] {
					t.Fatalf("width %d overflow: %q", size[0], ansi.Strip(r))
				}
			}
		}
	}
}

func TestTopicFoldTargets(t *testing.T) {
	u := topicApp(t)
	root := u.s
	doubleClickTopic(t, u, 0)
	first := u.s
	u.focusTopic(0, nil)
	doubleClickTopic(t, u, 1)
	u.focusTopic(0, nil)
	u.frame()
	g := u.pane()
	p := u.layoutCache.frame.paragraphs[0]
	at := cell{p.first - u.selection.top + g.top, g.left + g.width}
	u.key(fmt.Sprintf("\x1b[<35;%d;%dM", at.col+1, at.row+1))
	rows, _, _ := u.frame()
	if !strings.Contains(ansi.Strip(rows[0]), "F1 First") {
		t.Fatal(visibleLines(rows))
	}
	u.cancel = func() {}
	mouseAt(u, "down", at.col, at.row)
	if u.s.ID != root.ID || !u.busy() {
		t.Fatal("switched during a turn")
	}
	u.cancel = nil
	mouseAt(u, "down", at.col, at.row)
	if u.s.ID != first.ID {
		t.Fatal("divider went to a sibling instead of the linked column")
	}
	u.frame()
	mouseAt(u, "down", u.folds.left-1, u.folds.top)
	if u.s.ID != root.ID {
		t.Fatal("return link went to a sibling instead of the root")
	}
}
