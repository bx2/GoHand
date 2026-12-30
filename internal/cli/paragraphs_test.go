package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/anchors"
	"gohand/internal/model"
)

func TestDoubleClickQuotesParagraph(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Mouse = 50, 30, true
	id := u.s.ID
	u.push("assistant", "First paragraph.\n\nSecond paragraph that wraps across multiple rows without losing spaces.")
	for _, draft := range []string{"", "Explain this.", "!!echo secret", "!pwd", "/new"} {
		u.editor.Set(draft)
		at := len(draft) / 2
		u.editor.At = at
		u.frame()
		ps := u.layoutCache.frame.paragraphs
		if len(ps) != 2 {
			t.Fatal(ps)
		}
		y := ps[1].first - u.selection.top
		for range 2 {
			mouseAt(u, "down", 5, y)
			mouseAt(u, "up", 5, y)
		}
		if draft != "" && (draft[0] == '!' || draft[0] == '/') {
			if u.editor.Text != draft || u.editor.At != at || u.busy() {
				t.Fatal("command changed", u.editor.Text)
			}
			continue
		}
		want := "> Second paragraph that wraps across multiple rows without losing spaces.\n\n" + draft
		if u.editor.Text != want || u.editor.At != len(want)-len(draft)+at || u.s.ID != id || u.busy() || len(u.s.Prompts()) != 0 {
			t.Fatal(u.editor.Text, u.s.ID, u.log)
		}
		u.key("\x1f")
		if u.editor.Text != draft || u.editor.At != at {
			t.Fatal("undo lost draft or cursor", u.editor.Text, u.editor.At)
		}
	}
}

func TestParagraphHoverMarkdown(t *testing.T) {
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

func TestParagraphHoverPaneFocus(t *testing.T) {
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

func TestQuoteKeepsDraftBindingsLiteral(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, shotA, 0600); err != nil {
		t.Fatal(err)
	}
	const paste = "[Pasted text #1 +3 lines]"
	u.pastes = map[string]string{paste: "expanded"}
	u.images = map[string]string{"[Image #1]": "private", "[Image #2]": model.DataURL(shotA)}
	quote := "> " + paste + " [Image #1]\n> " + path + "\n\n"
	if msg := u.compose(u.expandPastes(quote)); msg.Text != quote || len(msg.Images) != 0 {
		t.Fatal(msg)
	}
	body := quote + "expanded [Image #2]"
	msg := u.compose(u.expandPastes(quote + paste + " [Image #2]"))
	if msg.Text != body || len(msg.Images) != 1 || msg.Images[0].String("image_url") != model.DataURL(shotA) {
		t.Fatal(msg)
	}
	if got := u.restorePrompt(body, msg.Images); got != body {
		t.Fatal(got)
	}
}

func TestPasteInsideQuote(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.editor.Set("> first\n> ")
	u.paste(strings.Repeat("line\n", 20) + "last")
	want := "> first\n> " + strings.Repeat("line\n> ", 20) + "last"
	if u.editor.Text != want || len(u.pastes) != 0 {
		t.Fatal(u.editor.Text)
	}
	u.addImage(shotA)
	if u.editor.Text != want || !strings.Contains(u.flash, "outside the quote") {
		t.Fatal(u.editor.Text, u.flash)
	}
	u.editor.Insert("\n\n")
	u.paste(strings.Repeat("line\n", 20))
	if len(u.pastes) != 1 {
		t.Fatal("paste after quote was not collapsed")
	}
}

func TestAnchoredParagraphClicks(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Mouse = 36, 35, true
	u.observe("text", Item{"delta": "[#] First."})
	u.frame()
	u.observe("assistant", Item{"anchored": true, "text": "[#A00/v1] **First.**\n\n[#A00/v2] Second paragraph that wraps across multiple rows.\n\nUnmarked."})
	u.editor.Set("draft")
	u.editor.At = 2
	u.frame()
	layout := u.layoutCache.frame
	ps := layout.paragraphs
	if len(ps) != 3 || ps[1].end-ps[1].first < 2 {
		t.Fatal(ps, visibleLines(layout.rows))
	}
	if got := ansi.Strip(layout.rows[ps[0].first]); got != "A00 First." {
		t.Fatalf("gutter: %q", got)
	}
	for i, want := range []string{"dr @A00/v1 aft", "dr @A00/v2 aft", "> Unmarked.\n\ndraft"} {
		x, y := 1, ps[i].end-1-u.selection.top
		if i == 1 {
			x = 7 // continuation row
		}
		for range 2 {
			mouseAt(u, "down", x, y)
			mouseAt(u, "up", x, y)
		}
		if u.editor.Text != want || u.editor.At != len(want)-len("aft") {
			t.Fatal(i, u.editor.Text, u.editor.At)
		}
		u.key("\x1f")
		if u.editor.Text != "draft" || u.editor.At != 2 {
			t.Fatal("undo lost draft or cursor")
		}
	}
}

func TestAnchoredParagraphSelection(t *testing.T) {
	u, clipboard := mouseApp(t)
	u.screen.Width = 32
	const prose = "Café with enough words to wrap across multiple rows."
	u.observe("assistant", Item{"anchored": true, "text": "[#A00/v1] " + prose + "\n\n```\n[#B22/v2] literal\n```\n\n[#B22/v2] Last."})
	u.frame()
	layout := u.layoutCache.frame
	if len(layout.paragraphs) != 3 || !strings.HasPrefix(visibleLines(layout.rows), "A00 Café") || !strings.HasSuffix(visibleLines(layout.rows), "B22 Last.") || !strings.Contains(visibleLines(layout.rows), "[#B22/v2] literal") {
		t.Fatal(visibleLines(layout.rows))
	}
	p := layout.paragraphs[0]
	mouseAt(u, "down", 0, p.first)
	mouseAt(u, "up", u.screen.Width-1, p.end-1)
	if got := clipboard(); got != prose {
		t.Fatalf("copied %q", got)
	}
	if layout.runs[0].col != 4 {
		t.Fatal(layout.runs[0])
	}
}

func TestAnchorRequiresCanonicalEvent(t *testing.T) {
	u := screenApp(t)
	const body = "[#A00/v1] First.\n\n[#] Raw.\n\n[#A01] Unversioned."
	for _, enabled := range []bool{false, true, false} {
		reply := u.markdown.completed(0, body, 50, enabled)
		shown := visibleLines(reply.rows)
		if strings.Contains(shown, "[#A00/v1]") == enabled || !strings.Contains(shown, "[#] Raw.") || !strings.Contains(shown, "[#A01] Unversioned.") {
			t.Fatal(enabled, shown)
		}
	}
}

func TestMixedAnchorAndQuoteClicks(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Mouse = 60, 35, true
	u.observe("assistant", Item{"text": "[#A00/v1] Idea.\n\n[Image #1]", "anchored": true})
	u.frame()
	for _, first := range []int{0, 1} {
		u.editor.Set("")
		u.images = map[string]string{"[Image #1]": "private"}
		for _, i := range []int{first, 1 - first} {
			y := u.layoutCache.frame.paragraphs[i].first - u.selection.top
			for range 2 {
				mouseAt(u, "down", 5, y)
				mouseAt(u, "up", 5, y)
			}
		}
		if msg := u.compose(u.editor.Text); len(msg.Images) != 0 || !strings.Contains(msg.Text, "> [Image #1]") || !strings.Contains(msg.Text, "@A00/v1") {
			t.Fatal(u.editor.Text, msg)
		}
	}
}

func TestAnchorMarkerIsolation(t *testing.T) {
	u := screenApp(t)
	reply := u.markdown.completed(0, "&#1;A00/v1 Literal\n\n[#A00/v1] Actual", 50, true)
	if len(reply.refs) != 1 || reply.refs[len(reply.rows)-1] != "A00/v1" || reply.refs[0] != "" {
		t.Fatal(reply.rows, reply.refs)
	}
	// An empty rendered first paragraph is trimmed. Never transfer its ID.
	empty := u.markdown.appendMarkedRows(renderedReply{}, "tagA00/v1 \n\nPlain", nil, anchors.Parse("[#A00/v1] x"), "tag")
	if len(empty.refs) != 0 {
		t.Fatal(empty)
	}
}

func TestAnchorGutterWidth(t *testing.T) {
	u := screenApp(t)
	const body = "Words long enough to wrap across several lines.\n\n```\nexample\n```"
	plain := u.markdown.lines(0, body, 16)
	for _, label := range []string{"A00", "A99", "B00", "J99", "Z99", "A0A", "ZZZ"} {
		reply := u.markdown.completed(1, "[#"+label+"/v2] "+body, 16, true)
		var frame timeline
		frame.reply(reply)
		width := 4
		if visibleLines(reply.rows) != visibleLines(plain.rows) {
			t.Fatalf("%s changed wrapping: %q", label, reply.rows)
		}
		if frame.runs[0].col != width || !strings.HasPrefix(ansi.Strip(frame.rows[0]), label+" Words") {
			t.Fatal(label, visibleLines(frame.rows))
		}
	}
}

func TestAnchorExhaustion(t *testing.T) {
	u := screenApp(t)
	reply := u.markdown.completed(0, "[#A31/v2] First.\n\nNext.", 40, true)
	var frame timeline
	frame.reply(reply)
	if got := visibleLines(frame.rows); got != "A31 First.\n │\n │  Next." {
		t.Fatal(got)
	}
}

func TestAnchorAtQuoteBoundary(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.screen.Width, u.screen.Height, u.screen.Mouse = 60, 35, true
	u.observe("assistant", Item{"text": "[#A44/v1] Idea.", "anchored": true})
	const before = "Café\n"
	const quoted = "> [Image #1]"
	for offset, want := range []string{"@A44/v1\n> [Image #1]", "> @A44/v1 [Image #1]", "> @A44/v1 [Image #1]"} {
		u.editor.Set(before + quoted)
		u.editor.At = len(before) + offset
		u.images = map[string]string{"[Image #1]": "private"}
		u.frame()
		y := u.layoutCache.frame.paragraphs[0].first - u.selection.top
		for range 2 {
			mouseAt(u, "down", 5, y)
			mouseAt(u, "up", 5, y)
		}
		if len(u.menu) != 0 {
			t.Fatal("click reopened menu", u.menu)
		}
		if msg := u.compose(u.editor.Text); len(msg.Images) != 0 || msg.Text != before+want {
			t.Fatal(offset, msg)
		}
	}
}
