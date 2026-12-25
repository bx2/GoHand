package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/termui"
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
	u.editor.Pastes = map[string]string{paste: "expanded"}
	u.editor.Images = map[string]string{"[Image #1]": "private", "[Image #2]": "attached"}
	quote := "> " + paste + " [Image #1]\n> " + path + "\n\n"
	if msg := u.compose(quote); msg.Text != quote || len(msg.Images) != 0 {
		t.Fatal(msg)
	}
	body := quote + "expanded [Image #2]"
	msg := u.compose(quote + paste + " [Image #2]")
	if msg.Text != body || len(msg.Images) != 1 || msg.Images[0].String("image_url") != "attached" {
		t.Fatal(msg)
	}
	if got := u.restorePrompt(body, msg.Images, nil); got != body {
		t.Fatal(got)
	}
}

func TestPasteInsideQuote(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.editor.Set("> first\n> ")
	u.paste(strings.Repeat("line\n", 20) + "last")
	want := "> first\n> " + strings.Repeat("line\n> ", 20) + "last"
	if u.editor.Text != want || len(u.editor.Pastes) != 0 {
		t.Fatal(u.editor.Text)
	}
	u.addImage(shotA)
	if u.editor.Text != want || !strings.Contains(u.flash, "outside the quote") {
		t.Fatal(u.editor.Text, u.flash)
	}
	u.editor.Insert("\n\n")
	u.paste(strings.Repeat("line\n", 20))
	if len(u.editor.Pastes) != 1 {
		t.Fatal("paste after quote was not collapsed")
	}
}

func TestQuoteIntroducedByPasteKeepsNextMarkerLiteral(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.addImage(shotA)
	u.editor.At = 0
	body := strings.Repeat("line\n", 21) + "> quoted"
	u.paste(body)
	msg := u.compose(u.editor.Text)
	if msg.Text != body+" [Image #1] " || len(msg.Images) != 0 {
		t.Fatalf("quoted marker attached %d images to %q", len(msg.Images), msg.Text)
	}
}

func TestQuotedDraftSurvivesHistory(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	u.history, u.historyAt = []string{"old"}, 1
	u.addImage(shotA)
	body := strings.Repeat("private\n", 21)
	u.paste(body)
	u.editor.Prepend("> ")
	u.handleKeys([]string{termui.Up, termui.Down})
	if got := u.compose(u.editor.Text); got.Text != u.editor.Text || len(got.Images) != 0 {
		t.Fatal("history made a quoted marker active")
	}
	u.handleKeys([]string{"\x01", "\x04", "\x04"})
	if got := u.compose(u.editor.Text); !strings.Contains(got.Text, body) || len(got.Images) != 1 {
		t.Fatal("history lost the parked draft's bindings")
	}
}

func TestConsecutivePastesRespectExpandedQuote(t *testing.T) {
	u := sessionApp(t, "http://127.0.0.1:1")
	if err := os.WriteFile(filepath.Join(u.c.Dir, "private.png"), shotA, 0600); err != nil {
		t.Fatal(err)
	}
	u.paste(strings.Repeat("line\n", 21) + "> quoted")
	u.paste(strings.Repeat("private\n", 21) + "private.png\n")
	before := u.compose(u.editor.Text)
	if len(before.Images) != 0 || !strings.Contains(before.Text, "> quoted [Pasted text #2") {
		t.Fatal("second paste should stay literal")
	}
	if shown := expandPastes(u.editor.Text, u.editor.Pastes); shown != before.Text {
		t.Error("timeline disagrees with prompt")
	}
	u.editDraft(func(name string) error {
		data, err := os.ReadFile(name)
		if string(data) != before.Text {
			t.Error("external editor exposed a quoted paste")
		}
		return err
	})
	if after := u.compose(u.editor.Text); after.Text != before.Text || len(after.Images) != 0 {
		t.Error("unchanged external edit attached private data")
	}
}

func TestEditedQuotedPasteKeepsOnlySurvivingBinding(t *testing.T) {
	for _, how := range []string{"keep", "delete", "unquote"} {
		t.Run(how, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			body := strings.Repeat("private\n", 21)
			literal := "example [Pasted text #2 +22 lines]" + strings.Repeat("\nline", 21)
			u.paste(literal)
			u.editor.Insert("\n")
			u.paste(body)
			u.editor.At = strings.IndexByte(u.editor.Text, '\n') + 1
			u.editor.Insert("> ")
			u.editDraft(func(name string) error {
				data, err := os.ReadFile(name)
				if err != nil {
					return err
				}
				before, marker, ok := strings.Cut(string(data), "\n> ")
				if !ok || strings.TrimSpace(before) != literal || strings.Contains(marker, "private") {
					t.Fatal("wrong text in external editor", string(data))
				}
				switch how {
				case "keep":
					before += "\n> " + marker
				case "unquote":
					before += "\n" + marker
				}
				return os.WriteFile(name, []byte(before+"\nadditional text"), 0600)
			})
			if how == "keep" {
				if strings.Contains(u.compose(u.editor.Text).Text, "private") {
					t.Fatal("quoted paste expanded")
				}
				u.editor.At = strings.Index(u.editor.Text, "\n> ") + 1
				u.key("\x04")
				u.key("\x04")
			}
			got := u.compose(u.editor.Text).Text
			want := 21
			if how == "delete" {
				want = 0
			}
			if !strings.HasPrefix(got, literal) || strings.Count(got, "private") != want || !strings.HasSuffix(got, "additional text") {
				t.Fatalf("edited draft expanded the wrong markers: %q", got)
			}
		})
	}
}
