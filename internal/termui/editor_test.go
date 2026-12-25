package termui

import (
	"strings"
	"testing"
)

func TestGraphemeAndAttachmentBoundaries(t *testing.T) {
	var e Editor
	for _, word := range []string{"👩‍💻", "月", "e\u0301", "[Image #22]", "[Pasted text #1 +8 lines]"} {
		e.Set("a" + word + "🇦🇺")
		e.Key(Left)
		e.Key(Left)
		if e.Before() != "a" {
			t.Fatal(word, e.Before())
		}
		e.Key(Right)
		e.Key("\x7f")
		if e.Text != "a🇦🇺" {
			t.Fatal(e.Text)
		}
	}
}

func TestTerminalSequences(t *testing.T) {
	for seq, want := range map[string]string{
		"\x1b[44:60;4u": Lower, "\x1b[27;4;46~": Raise, "\x1b[62;3u": Raise, "\x1b[13;2u": "\n",
		"\x1b[45;3u": Smaller, "\x1b[61;3u": Larger, "\x1b[27;3;45~": Smaller, "\x1b[27;3;61~": Larger,
		"\x1b[45:95;3u": Smaller, "\x1b[61:43;3u": Larger,
		"\x1b[59;3u": Slower, "\x1b[39;3u": Faster, "\x1b[27;3;59~": Slower, "\x1b[27;3;39~": Faster,
		"\x1b[59:58;3u": Slower, "\x1b[39:34;3u": Faster, "\x1b[44;4u": Lower, "\x1b[46;4u": Raise,
	} {
		got, n := decode([]byte(seq))
		if n != len(seq) || mappings[got] != want {
			t.Errorf("%q is %q", seq, mappings[got])
		}
	}
	for _, seq := range []string{"\x1b[44;3u", "\x1b[46;3u", "\x1b[27;3;44~", "\x1b[46:62;3u"} {
		if _, ok := mappings[seq]; ok {
			t.Errorf("unexpected mapping for old speed shortcut %q", seq)
		}
	}
	raw := Paste + "☕\n\x1b[A\n"
	if _, n := decode([]byte(raw)); n != 0 {
		t.Fatal("partial paste treated as keystrokes")
	}
	key, n := decode([]byte(raw + endPaste + Enter))
	if key != raw || n != len(raw+endPaste) {
		t.Fatal(key, n)
	}
}

func TestCursorStyleChanges(t *testing.T) {
	var screen Terminal
	for _, step := range []struct {
		style CursorStyle
		want  string
	}{
		{CursorDefault, ""},
		{CursorBar, "\x1b[6 q"},
		{CursorBar, ""},
		{CursorBlock, "\x1b[2 q"},
		{CursorDefault, "\x1b[0 q"},
		{CursorDefault, ""},
	} {
		if got := screen.setCursorStyle(step.style); got != step.want {
			t.Errorf("cursor style %d: got %q, want %q", step.style, got, step.want)
		}
	}
}

func TestSecretEntry(t *testing.T) {
	p := Panel{Title: "OpenAI API key", Prompt: true, Secret: true}
	p.Key(Paste + "not-for-display")
	rows, _, _ := p.Rows(78, 20, "", "", "")
	if strings.Contains(strings.Join(rows, ""), p.Input.Text) {
		t.Fatal("secret rendered")
	}
}

func TestPrependKeepsCursorAcrossMarkerRename(t *testing.T) {
	const quote = "> [Image #9]\n\n"
	for _, before := range []string{"", "é", "é[Image #9]", "é[Image #9]月"} {
		e := Editor{LastImage: 8}
		e.Insert("é" + e.BindImage("attached", "") + "月")
		e.At = len(before)
		e.Prepend(quote)
		e.Insert("x")
		want := before + "x" + "é[Image #9]月"[len(before):]
		if e.Text != quote+strings.ReplaceAll(want, "#9", "#10") || e.Images["[Image #10]"] != "attached" {
			t.Errorf("cursor after %q: %q, %v", before, e.Text, e.Images)
		}
	}
}
