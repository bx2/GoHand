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
		"\x1b[44:60;4u": Lower, "\x1b[27;4;46~": Raise, "\x1b[62;3u": Raise,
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

func TestTerminalEnterKeys(t *testing.T) {
	for seq, want := range map[string]string{
		"\r": Enter, "\n": "\n", "\x1b\r": AltEnter,
		"\x1b[13;2u": "\n", "\x1b[27;2;13~": "\n",
		"\x1b[13;3u": AltEnter, "\x1b[27;3;13~": AltEnter,
		"\x1b[13;5u": "\n", "\x1b[27;5;13~": "\n",
		"\x1b[13;9u": Enter, "\x1b[27;9;13~": Enter,
	} {
		term := Terminal{buf: []byte(seq)}
		keys, err := term.Read(0)
		if err != nil || len(keys) != 1 || keys[0] != want {
			t.Errorf("Read(%q) = %q, %v; want [%q], nil", seq, keys, err, want)
		}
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

func TestDraftHistoryLimits(t *testing.T) {
	var e Editor
	for range 201 {
		e.Insert("a")
	}
	for range 201 {
		e.Key("\x1f")
	}
	if e.Text != "a" || e.At != 1 {
		t.Fatal("expected 200 undo steps for a small draft")
	}
	for range 200 {
		e.Key("\x1b_")
	}
	if e.Text != strings.Repeat("a", 201) || e.At != 201 {
		t.Fatal("redo lost a small edit")
	}

	large := strings.Repeat("a", maxHistoryBytes/2)
	e.Set(large)
	e.Insert("b")
	e.Insert("c") // Both snapshots together are one byte over budget.
	e.Key("\x1f")
	e.Key("\x1f")
	if e.Text != large+"b" || e.At != len(large)+1 {
		t.Fatal("expected only the newest snapshot")
	}
	e.Insert("d") // Abandon the large redo branch and reuse its budget.
	e.Key("\x1f")
	e.Key("\x1b_")
	if e.Text != large+"bd" || e.historyBytes != len(large)+1 {
		t.Fatal("redo did not follow the new branch")
	}
}

func TestOversizedDraftHistory(t *testing.T) {
	var e Editor
	e.Set("before")
	e.Insert(strings.Repeat("x", maxHistoryBytes))
	e.Key("\x1f")
	e.Key("\x1b_")
	if e.Text != "before" || e.historyBytes != 0 {
		t.Fatal("oversized draft retained by redo")
	}
	e.Insert(strings.Repeat("x", maxHistoryBytes))
	e.Replace(len(e.Text), "after")
	e.Key("\x1f")
	if e.Text != "after" || e.historyBytes != 0 {
		t.Fatal("undo skipped over an evicted draft")
	}
}

func TestTerminalStatus(t *testing.T) {
	var screen Terminal
	working := func() string { return screen.setStatus("𝓖 ● Review\a\x1b\u009c\nnotes", "working", "") }
	if got := working(); got != "" {
		t.Fatalf("redirected: %q", got)
	}
	screen.tty = true
	first := working()
	if first != "\x1b[22;0t\x1b]7501;?\x1b\\\x1b]0;𝓖 ● Review notes\a\x1b]7501;state=working:app=gohand\a" || working() != "" {
		t.Fatalf("initial: %q", first)
	}
	if got := screen.setStatus("𝓖 ○ Review notes", "working", ""); got != "\x1b]0;𝓖 ○ Review notes\a" {
		t.Fatalf("pulse: %q", got)
	}
	screen.setStatus("𝓖 ! Review notes", "blocked", "question")
	if got := screen.setStatus("𝓖 ! Review notes", "blocked", "auth"); got != "\x1b]7501;state=blocked:app=gohand:kind=auth\a" {
		t.Fatalf("auth: %q", got)
	}
	if got := screen.clearStatus(); got != "\x1b]7501;state=clear\a\x1b[23;0t" || screen.clearStatus() != "" {
		t.Fatalf("close: %q", got)
	}
	if got := working(); got != first {
		t.Fatalf("after editor: %q", got)
	}
}

// Captured from Rex 1.0.1 in response to statusQuery.
const rexStatusReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

func TestStatusReply(t *testing.T) {
	for _, reply := range []string{statusQuery, "\x1b]7501;?\a", rexStatusReply, "\x1b]7501;?:states=working,idle\a"} {
		screen := Terminal{tty: true, buf: []byte("a" + reply + "b")}
		screen.setStatus("Review", "idle", "")
		keys, err := screen.Read(0)
		if err != nil || !screen.NativeStatus || strings.Join(keys, "") != "ab" {
			t.Fatalf("reply %q: native=%v keys=%q err=%v", reply, screen.NativeStatus, keys, err)
		}
		screen.clearStatus()
		if screen.NativeStatus {
			t.Fatal("retained support after close")
		}
	}
}

func TestStatusReportIsNotReply(t *testing.T) {
	screen := Terminal{tty: true, buf: []byte("\x1b]7501;state=working:app=gohand\a")}
	screen.setStatus("Review", "idle", "")
	if _, err := screen.Read(0); err != nil || screen.NativeStatus {
		t.Fatalf("report enabled native status: native=%v err=%v", screen.NativeStatus, err)
	}
}

func TestPartialStatusReply(t *testing.T) {
	for _, reply := range []string{statusQuery, rexStatusReply} {
		for i := 2; i < len(reply); i++ {
			prefix := []byte(reply[:i])
			if _, n := decode(prefix); n != 0 || !partialStatusReply(prefix) {
				t.Fatalf("lost partial reply %q", prefix)
			}
		}
	}
	if partialStatusReply([]byte("\x1b]7501;?:" + strings.Repeat("x", 4096))) {
		t.Fatal("held oversized reply")
	}
	if partialStatusReply([]byte(Esc)) || partialStatusReply([]byte("\x1b]x")) {
		t.Fatal("held unrelated input")
	}
}

func TestFinishStatusReply(t *testing.T) {
	fragment := rexStatusReply[:30]
	for _, tc := range []struct {
		initial string
		reads   []string
		want    string
	}{
		{fragment, nil, ""},
		{fragment, []string{"abc", "\r\x03"}, "abc\r\x03"},
		{fragment + "\x03", nil, "\x03"},
		{fragment + "\r", nil, "\r"},
		{fragment, []string{rexStatusReply[30:50], rexStatusReply[50:]}, rexStatusReply},
		{rexStatusReply[:len(rexStatusReply)-1], []string{"\\"}, rexStatusReply},
	} {
		screen := Terminal{buf: []byte(tc.initial)}
		err := screen.finishStatusReply(func(timeout int) (bool, error) {
			if len(tc.reads) == 0 {
				return false, nil
			}
			screen.buf = append(screen.buf, tc.reads[0]...)
			tc.reads = tc.reads[1:]
			return true, nil
		})
		if err != nil || string(screen.buf) != tc.want {
			t.Fatalf("initial %q: left %q, want %q, err=%v", tc.initial, screen.buf, tc.want, err)
		}
	}
}
