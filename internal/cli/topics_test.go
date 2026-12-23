package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/model"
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
	if len(u.tree) != 2 || u.active != 1 || u.editor.Text != "" || len(u.images) != 0 || len(u.history) != 0 || len(u.log) != 0 {
		t.Fatal(u.tree, u.editor.Text)
	}
	u.editor.Insert("private discussion")
	u.key(termui.Enter)
	finishImageTurn(t, u)
	u.editor.Set("first draft")
	doubleClickTopic(t, u, 1)
	leaf := u.s
	u.editor.Insert("leaf draft")
	rows, x, _ := u.frame()
	if u.active != 2 || x < u.folds.left || strings.Count(visibleLines(rows), "●") != 2 || strings.Contains(visibleLines(rows), "○") || strings.Contains(visibleLines(rows), "private discussion") {
		t.Fatal(visibleLines(rows))
	}
	mouseAt(u, "down", 0, 0)
	if u.s.ID != root.ID || u.editor.Text != rootDraft || u.images["[Image #1]"] != "root-image" || !strings.Contains(u.expandPastes(rootDraft), "long paste") {
		t.Fatal(u.s.ID, u.editor.Text, u.images)
	}
	doubleClickTopic(t, u, 1)
	rows, _, _ = u.frame()
	if len(u.tree) != 4 || u.active != 1 || u.tree[2].Session.ID != first.ID || u.tree[3].Session.ID != leaf.ID || u.tree[3].Parent != 2 || strings.Count(visibleLines(rows), "●") != 3 {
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
	top := u.selection.top - u.layoutCache.frame.messages[0]
	u.startTopic(u.layoutCache.frame.paragraphs[0])
	u.frame()
	mouseAt(u, "down", 1, 0)
	u.frame()
	if u.s.ID != root.ID || u.selection.top-u.layoutCache.frame.messages[0] != top {
		t.Fatal("scroll changed", u.selection.top, top)
	}
	u.key("\x1b[1;2C")
	rows, _, _ := u.frame()
	if len(u.folds.dots) != 1 || strings.Count(visibleLines(rows), "●") != 1 || strings.Contains(visibleLines(rows), "○") {
		t.Fatalf("expected one topic, not a dot per message:\n%s", visibleLines(rows))
	}
	for at := range u.folds.dots {
		mouseAt(u, "down", at.col, at.row)
		rows, _, _ = u.frame()
		if u.s.ID != root.ID || u.selection.top != u.layoutCache.frame.paragraphs[0].first {
			t.Fatal(visibleLines(rows))
		}
	}
}

func TestResumeActiveTopic(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	root := u.s
	if err := root.Rename("Saved root"); err != nil {
		t.Fatal(err)
	}
	if err := root.Append("assistant", Item{"text": "First"}); err != nil {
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

func TestTopicWindow(t *testing.T) {
	u := screenApp(t)
	u.views = map[string]*topicView{}
	for i := range 10 {
		id := fmt.Sprint(i)
		u.tree = append(u.tree, session.TopicNode{Session: session.Session{ID: id}, Parent: i - 1, Link: session.Topic{Focus: "長い topic title"}})
	}
	u.children, u.offsets = topicChildren(u.tree), map[int]int{}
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
	mouseAt(u, "down", 1, 0)
	if u.s.ID != root.ID {
		t.Fatal("root fold went to a sibling")
	}
}

func TestTopicLocalHistoryAndModelFocus(t *testing.T) {
	u := topicApp(t)
	root := u.s
	rows, _, _ := u.frame()
	if strings.ContainsAny(visibleLines(rows), "●○") {
		t.Fatal(visibleLines(rows))
	}
	doubleClickTopic(t, u, 1)
	branch := u.s
	rows, _, _ = u.frame()
	if u.folds.left != 4 || strings.Contains(visibleLines(rows), "What are the findings?") || strings.Contains(visibleLines(rows), "GoHand") || strings.Count(visibleLines(rows), "●") != 1 {
		t.Fatal(visibleLines(rows))
	}
	u.key(termui.Up)
	if u.editor.Text != "" {
		t.Fatal("inherited draft", u.editor.Text)
	}
	u.editor.Insert("Discuss this option")
	u.key(termui.Enter)
	finishImageTurn(t, u)
	inputs := func() []string {
		var input []string
		for _, item := range u.a.Items() {
			if item.String("role") == "user" {
				input = append(input, model.Text(item["content"]))
			}
		}
		return input
	}
	input := inputs()
	if len(input) != 2 || !strings.Contains(input[0], "What are the findings?") || !strings.Contains(input[1], "F2 Second topic.") || !strings.HasSuffix(input[1], "Discuss this option") {
		t.Fatal(input)
	}
	u.focusTopic(0, nil)
	u.focusTopic(1, nil)
	rows, _, _ = u.frame()
	if len(u.history) != 1 || u.history[0] != "Discuss this option" || len(u.layoutCache.frame.paragraphs) != 2 || u.layoutCache.frame.paragraphs[0].reply != 2 || strings.Contains(visibleLines(rows), "What are the findings?") {
		t.Fatal(u.history, visibleLines(rows))
	}
	u.submit("One more")
	finishImageTurn(t, u)
	input = inputs()
	if len(input) != 3 || input[2] != "One more" {
		t.Fatalf("wrong local prompts: %d", len(input))
	}
	u.rewind()
	if len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "Discuss this option" {
		t.Fatal(u.panel.Choices)
	}
	u.key(termui.Up)
	u.key(termui.Enter)
	u.key(termui.Enter)
	if len(u.history) != 0 || u.editor.Text != "Discuss this option" || len(branch.Prompts()) != 1 || len(root.Prompts()) != 1 {
		t.Fatal(u.history, u.editor.Text, branch.Prompts())
	}
}

func TestTopicFocusOnCommittedPrompt(t *testing.T) {
	for _, how := range []string{"queue", "withdraw", "locked", "orphan", "rewound"} {
		t.Run(how, func(t *testing.T) {
			u := topicApp(t)
			defer u.closeAgent()
			root := u.s
			doubleClickTopic(t, u, 1)
			switch how {
			case "queue":
				u.submit("!!echo hello")
				u.submit("Why?")
			case "withdraw":
				u.submit("!!echo hello")
				u.submit("Withdraw this")
				u.key(termui.Up)
				finishImageTurn(t, u)
			case "locked":
				lock, err := u.s.Lock()
				if err != nil {
					t.Fatal(err)
				}
				u.submit("Blocked")
				finishImageTurn(t, u)
				lock.Close()
			case "orphan":
				if err := root.Remove(false); err != nil {
					t.Fatal(err)
				}
				u.open(u.s, false, true)
				u.rewind()
				if u.panel != nil || len(u.history) != 0 || len(u.log) != 0 {
					t.Fatal("exposed parent history", u.history, u.log)
				}
			case "rewound":
				u.submit("First try")
				finishImageTurn(t, u)
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			}
			u.submit("Explain please")
			finishImageTurn(t, u)
			var inputs []string
			for _, item := range u.a.Items() {
				if item.String("role") == "user" {
					inputs = append(inputs, model.Text(item["content"]))
				}
			}
			if len(inputs) != 2 || !strings.Contains(inputs[1], "F2 Second topic.") || !strings.HasSuffix(inputs[1], "Explain please") {
				t.Fatal(inputs)
			}
			if got := u.s.Prompts(); len(got) != 2 || strings.Contains(got[1], "F2 Second topic.") {
				t.Fatal(got)
			}
		})
	}
}

func TestTopicSwitchClearsEscapeAndKeepsPendingScroll(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	u.editor.Set("keep this draft")
	doubleClickTopic(t, u, 0)
	for range 5 {
		u.submit("follow up")
		finishImageTurn(t, u)
	}
	u.screen.Height = 23
	u.scroll = 8
	u.frame()
	top := u.selection.top
	u.startTopic(u.layoutCache.frame.paragraphs[0])
	u.frame()
	u.key(termui.Esc)
	u.handleKeys([]string{"\x1b[1;2D", "\x1b[1;2D"})
	u.key(termui.Esc)
	if u.active != 0 || u.editor.Text != "keep this draft" {
		t.Fatalf("escape carried over: %q", u.editor.Text)
	}
	u.frame()
	u.key("\x1b[1;2C")
	u.frame()
	if u.selection.top != top || u.scroll != 8 {
		t.Fatalf("lost position: top=%d, want %d; scroll=%d", u.selection.top, top, u.scroll)
	}
}

func TestTopicAnchorAfterRewind(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	doubleClickTopic(t, u, 0)
	old := u.s.ID
	u.editor.Set("old context")
	u.focusTopic(0, nil)
	u.rewind()
	u.key(termui.Enter)
	u.key(termui.Enter)
	u.editor.Set("Unrelated question")
	u.key(termui.Enter)
	finishImageTurn(t, u)
	// The fixture returns identical text and paragraph numbers for both questions.
	u.frame()
	if len(u.folds.dots) != 0 {
		t.Fatal("old topic rebound to a different turn")
	}
	doubleClickTopic(t, u, 0)
	if u.s.ID == old || len(u.tree) != 3 || u.editor.Text != "" {
		t.Fatal("reused a stale topic")
	}
	u.focusTopic(0, nil)
	u.frame()
	if len(u.folds.dots) != 1 {
		t.Fatal("replacement should have just one dot", u.folds.dots)
	}
	u.focusTopic(2, nil)
	if u.s.ID != old || u.editor.Text != "old context" {
		t.Fatal("lost the original branch")
	}
}

func TestTopicAnchorSurvivesWrappedCode(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	u.screen.Width = 80
	code := "```go\nfunc hello () {\n    " + strings.Repeat("a", 67) + "()\n}\n```\n\nSecond paragraph."
	if err := u.s.Append("assistant", Item{"text": code}); err != nil {
		t.Fatal(err)
	}
	u.reloadHistory()
	u.frame()
	index := len(u.layoutCache.frame.paragraphs) - 1
	doubleClickTopic(t, u, index)
	branch := u.s.ID
	u.editor.Set("keep this")
	u.focusTopic(0, nil)
	for _, width := range []int{80, 52, 94} {
		u.screen.Width = width
		u.frame()
		if len(u.folds.dots) != 1 || u.layoutCache.frame.paragraphs[index].focus != "Second paragraph." {
			t.Fatalf("width %d: %+v", width, u.layoutCache.frame.paragraphs)
		}
	}
	doubleClickTopic(t, u, index)
	if u.s.ID != branch || u.editor.Text != "keep this" {
		t.Fatal("duplicate topic after a reflow")
	}
}

func TestTopicResumeWhileRootBusy(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	root := u.s
	doubleClickTopic(t, u, 0)
	branch := u.s.ID
	u.focusTopic(0, nil)
	lock, err := root.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	u.focusTopic(1, nil)
	if u.s.ID != branch || root.InteractiveResume(root.TopicTree()).ID != branch || u.resumeID() != root.ID {
		t.Fatal("wrong resume destination")
	}
	u.focusTopic(0, nil)
	if root.InteractiveResume(root.TopicTree()).ID != root.ID {
		t.Fatal("did not reset saved focus")
	}
}

func TestTopicInterleavedReplies(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	other, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if result := other.Submit(t.Context(), agent.Message{Text: "Another terminal"}, false); !result.OK() {
		t.Fatal(result)
	}
	u.submit("This terminal")
	finishImageTurn(t, u)
	// The visible second answer is the third on disk. All three are identical.
	doubleClickTopic(t, u, 2)
	child := u.s.ID
	if u.tree[1].Link.Reply != 3 {
		t.Fatal(u.tree[1].Link)
	}
	u.editor.Set("local topic draft")
	u.focusTopic(0, nil)
	u.frame()
	paras := u.layoutCache.frame.paragraphs
	if len(u.folds.dots) != 1 || !paras[4].matches(u.tree[1].Link) || paras[2].matches(u.tree[1].Link) {
		t.Fatal(paras)
	}
	doubleClickTopic(t, u, 4)
	if u.s.ID != child || u.editor.Text != "local topic draft" {
		t.Fatal("duplicated a topic")
	}
}

func TestTopicDiagramReflow(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	u.screen.Width = 44
	doubleClickTopic(t, u, 0)
	diagram := "```mermaid\nflowchart LR\nAlpha --> Beta --> Gamma\n```"
	if err := u.s.Append("assistant", Item{"text": diagram}); err != nil {
		t.Fatal(err)
	}
	u.reloadHistory()
	doubleClickTopic(t, u, 0)
	child := u.s.ID
	label := u.tree[2].Link.Focus
	u.focusTopic(1, nil)
	u.frame()
	para := u.layoutCache.frame.paragraphs[0]
	if label == para.focus || !strings.Contains(para.focus, "flowchart") || !para.matches(u.tree[2].Link) || len(u.folds.dots) != 2 {
		t.Fatalf("%q -> %q, dots: %v", label, para.focus, u.folds.dots)
	}
	doubleClickTopic(t, u, 0)
	if u.s.ID != child || len(u.tree) != 3 {
		t.Fatal("duplicated diagram topic")
	}
}

func TestUnfoldRechecksProjectTrust(t *testing.T) {
	u := topicApp(t)
	defer u.closeAgent()
	if err := config.SetTrust(u.c.Dir, true); err != nil {
		t.Fatal(err)
	}
	u.opts.actors = new(1)
	u.submit("/new")
	u.submit("New trusted session")
	finishImageTurn(t, u)
	root, parked := u.s, u.a
	if !parked.Config.Project || len(parked.Workers()) == 0 {
		t.Fatal("trusted session missing its worker")
	}
	doubleClickTopic(t, u, 0)
	if u.views[root.ID].workers != parked {
		t.Fatal("team not parked")
	}
	if err := config.SetTrust(u.c.Dir, false); err != nil {
		t.Fatal(err)
	}
	u.focusTopic(0, nil)
	if u.s.ID != root.ID || u.c.Project || u.a.Config.Project || u.a == parked {
		t.Fatal("restored revoked trust")
	}
}

func TestTopicAfterResizedBlock(t *testing.T) {
	for _, tc := range []struct {
		name, block, fallback string
		width, index          int
	}{
		{"diagram", "```mermaid\nflowchart LR\nA[Start] --> B[End]\n\nB --> C[Later]\n```", "flowchart LR", 37, 1},
		{"table", "| a | b | c | d | e |\n|---|---|---|---|---|\n| 1 | 2 | 3 | 4 | 5 |\n| 6 | 7 | 8 | 9 | 0 |", "a: 1", 30, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := topicApp(t)
			defer u.closeAgent()
			u.screen.Width = tc.width
			const label = "Discussion after block."
			if err := u.s.Append("assistant", Item{"text": tc.block + "\n\n" + label}); err != nil {
				t.Fatal(err)
			}
			u.reloadHistory()
			rows, _, _ := u.frame()
			if strings.Contains(visibleLines(rows), tc.fallback) {
				t.Fatal("expected wide layout", visibleLines(rows))
			}
			index := 2 + tc.index
			doubleClickTopic(t, u, index)
			child := u.s.ID
			u.focusTopic(0, nil)
			rows, _, _ = u.frame()
			ps := u.layoutCache.frame.paragraphs
			if !strings.Contains(visibleLines(rows), tc.fallback) || len(ps) != index+1 || ps[index].focus != label || !ps[index].matches(u.tree[1].Link) || len(u.folds.dots) != 1 {
				t.Fatalf("%+v\n%s", ps, visibleLines(rows))
			}
			doubleClickTopic(t, u, index)
			if u.s.ID != child {
				t.Fatal("duplicated topic")
			}
		})
	}
}
