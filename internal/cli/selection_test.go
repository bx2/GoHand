package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Feed real SGR mouse sequences. Keep the desktop clipboard out of tests.
func mouseApp(t *testing.T) (*app, func() string) {
	t.Helper()
	u := screenApp(t)
	u.screen.Mouse = true
	dir := t.TempDir()
	clip := filepath.Join(dir, "clipboard")
	for _, name := range []string{"pbcopy", "wl-copy", "xclip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n/bin/cat > \"$TEST_CLIP\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("TEST_CLIP", clip)
	return u, func() string {
		t.Helper()
		b, err := os.ReadFile(clip)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}
}

func mouseAt(u *app, what string, x, y int) {
	code, suffix := 0, "M"
	switch what {
	case "move":
		code = 32
	case "up":
		suffix = "m"
	case "wheel":
		code = 64
	}
	u.key(fmt.Sprintf("\x1b[<%d;%d;%d%s", code, x+1, y+1, suffix))
}

// Collect the cells that would actually be reversed by a terminal, including
// when a Markdown style reset interrupts the selection.
func highlighted(line string) string {
	var out strings.Builder
	active := false
	for len(line) > 0 {
		seq, _, n, _ := ansi.DecodeSequence(line, 0, nil)
		line = line[n:]
		switch seq {
		case reverse:
			active = true
		case reverseOff, reset, ansi.ResetStyle:
			active = false
		default:
			if active {
				out.WriteString(seq)
			}
		}
	}
	return ansi.Strip(out.String())
}

func TestSelectionDragAndClipboard(t *testing.T) {
	u, clip := mouseApp(t)
	u.push("assistant", "First **bold** and `code` last")
	before, _, _ := u.frame()
	mouseAt(u, "down", 10, 0)
	mouseAt(u, "move", 22, 0)
	rows, _, _ := u.frame()
	if highlighted(rows[0]) != "bold and code" || visibleLines(rows) != visibleLines(before) || clip() != "" {
		t.Fatalf("drag: %q, clipboard %q", rows[0], clip())
	}
	mouseAt(u, "up", 22, 0)
	if clip() != "bold and code" {
		t.Fatalf("clipboard: %q", clip())
	}
	rows, _, _ = u.frame()
	if !strings.Contains(rows[0], reverse) {
		t.Fatal("lost highlight on release")
	}
	mouseAt(u, "down", 8, 0)
	mouseAt(u, "up", 4, 0)
	if clip() != "First" {
		t.Fatalf("reverse: %q", clip())
	}
	mouseAt(u, "down", 11, 0)
	mouseAt(u, "up", 11, 0)
	rows, _, _ = u.frame()
	if strings.Contains(rows[0], reverse) || clip() != "First" {
		t.Fatal("a click should clear the highlight, not copy")
	}
	mouseAt(u, "down", 11, 0)
	mouseAt(u, "up", 11, 0)
	if clip() != "First" {
		t.Fatalf("double click: %q", clip())
	}
}

func TestSelectionOnlyTranscript(t *testing.T) {
	u, clip := mouseApp(t)
	u.s.ID = "test"
	u.push("user", "Question")
	u.push("assistant", "Answer")
	u.push("receipt", "Worked for 1s")
	u.editor.Set("/")
	u.menu = []choice{{Label: "/sensitive", Hint: "picker"}}
	rows, _, _ := u.frame()
	find := func(part string) int {
		t.Helper()
		for y, line := range rows {
			if strings.Contains(ansi.Strip(line), part) {
				return y
			}
		}
		t.Fatalf("%q not in %s", part, visibleLines(rows))
		return -1
	}
	q, answer := find("Question"), find("Answer")
	mouseAt(u, "down", 0, q)
	mouseAt(u, "move", 0, find("/sensitive"))
	rows, _, _ = u.frame()
	for i, line := range rows {
		if strings.Contains(line, reverse) != (i == q || i == answer) {
			t.Fatalf("selection on row %d: %q", i, line)
		}
	}
	if highlighted(rows[q]) != "Question" || highlighted(rows[answer]) != "Answer" {
		t.Fatal("selected a gutter or padding")
	}
	mouseAt(u, "up", 4, find("/sensitive"))
	if clip() != "Question\nAnswer" {
		t.Fatalf("crossed into menu: %q", clip())
	}
	for _, label := range []string{"GoHand", "Worked for", "/sensitive", "› /", "────"} {
		y := find(label)
		mouseAt(u, "down", 3, y)
		mouseAt(u, "move", 6, q)
		mouseAt(u, "up", 6, q)
		if clip() != "Question\nAnswer" || u.selection.selected() != "" {
			t.Fatalf("drag started on %q: %q", label, clip())
		}
	}
	u.menu = nil
	u.editor.Set("private draft")
	u.cancel = func() {}
	u.started = time.Now()
	u.activity = "Thinking"
	rows, _, _ = u.frame()
	for y := u.viewport; y < len(rows); y++ {
		mouseAt(u, "down", 2, y)
		mouseAt(u, "up", 12, y)
		if clip() != "Question\nAnswer" || u.selection.selected() != "" {
			t.Fatalf("selected control row %q", rows[y])
		}
	}
	u.ask("API key", "", "do not copy", true, func(string) {})
	rows, _, _ = u.frame()
	mouseAt(u, "down", 4, find("Question"))
	mouseAt(u, "up", 50, find("API key"))
	if clip() != "Question\nAnswer" || u.selection.selected() != "" {
		t.Fatal("selection during modal prompt")
	}
}

func TestSelectionRejoinsWrappedText(t *testing.T) {
	u, clip := mouseApp(t)
	u.screen.Width = 32
	const question = "first line of a question long enough to wrap twice on a narrow screen\nsecond line"
	const code = "func test() {\n  println(\"this is quite a long code line\")\n\n  next()\n}"
	const path = "projects/gohand/veryveryverylongfoldername/file.txt"
	u.push("user", question)
	u.push("assistant", "A **reply paragraph** that wraps, ending in `"+path+"`\n\n```go\n"+code+"\n```\n\n> A quote that also wraps over two lines.")
	u.frame()
	mouseAt(u, "down", 0, 0)
	mouseAt(u, "move", 31, u.bodyLines-1)
	rows, _, _ := u.frame()
	mouseAt(u, "up", 31, u.bodyLines-1)
	want := question + "\nA reply paragraph that wraps, ending in " + path + "\n\n" + code + "\n\nA quote that also wraps over two lines."
	if got := clip(); got != want {
		t.Fatalf("copied %q\nwant   %q\n%s", got, want, visibleLines(rows))
	}
}

func TestSelectionTableCells(t *testing.T) {
	u, clip := mouseApp(t)
	u.push("assistant", "| Label | Count |\n|---|---:|\n| a │ b | **4** |\n| 月 | 0 |")
	before, _, _ := u.frame()
	mouseAt(u, "down", 0, 1)
	mouseAt(u, "move", 80, 5)
	rows, _, _ := u.frame()
	if visibleLines(before) != visibleLines(rows) {
		t.Fatal("highlight damaged table")
	}
	if strings.Contains(rows[2], reverse) || strings.Contains(rows[4], reverse) || highlighted(rows[3]) != "a │ b4" {
		t.Fatalf("table selection: %q", rows[:7])
	}
	mouseAt(u, "up", 80, 5)
	if clip() != "Label\tCount\na │ b\t4\n月\t0" {
		t.Fatalf("table clipboard: %q", clip())
	}
}

func TestSelectionToolOutput(t *testing.T) {
	u, clip := mouseApp(t)
	u.push("user", "Check")
	u.observe("tool_start", Item{"name": "bash", "id": "cmd", "args": Item{"command": "cat f", "timeout_s": 10}})
	u.observe("tool_end", Item{"id": "cmd", "result": "literal │ and ›\n  indented\n[exit 0, 0.1s]"})
	u.push("assistant", "Done.")
	u.frame()
	mouseAt(u, "down", 0, 0)
	mouseAt(u, "up", 70, u.bodyLines-1)
	if clip() != "Check\nDone." {
		t.Fatalf("folded summary: %q", clip())
	}
	u.key("\x0f")
	u.frame()
	mouseAt(u, "down", 0, 0)
	mouseAt(u, "up", 70, u.bodyLines-1)
	if clip() != "Check\ncat f\nliteral │ and ›\n  indented\nDone." {
		t.Fatalf("expanded command: %q", clip())
	}
}

func TestSelectionScrollAndReset(t *testing.T) {
	u, clip := mouseApp(t)
	u.screen.Height = 11
	var lines []string
	for i := range 18 {
		lines = append(lines, fmt.Sprintf("row %02d", i))
	}
	u.push("assistant", "```text\n"+strings.Join(lines, "\n")+"\n```")
	u.frame()
	mouseAt(u, "down", 9, 3)
	mouseAt(u, "move", 4, 0)
	for i := range 5 {
		if !u.scrollSelection(time.Now().Add(time.Duration(i+1) * time.Second)) {
			t.Fatal("did not scroll")
		}
		u.frame()
	}
	if u.scroll != 5 {
		t.Fatal(u.scroll)
	}
	mouseAt(u, "up", 4, 0)
	if clip() != strings.Join(lines[7:16], "\n") {
		t.Fatalf("scroll selection %q", clip())
	}
	mouseAt(u, "down", 2, u.viewport-1)
	mouseAt(u, "up", 14, u.viewport-1)
	if u.selection.selected() != "" {
		t.Fatal("selected scroll hint")
	}
	mouseAt(u, "down", 4, 2)
	mouseAt(u, "move", 9, u.viewport-2)
	if !u.scrollSelection(time.Now().Add(time.Second)) {
		t.Fatal("did not scroll down")
	}
	u.frame()
	if u.scroll != 4 || u.selection.selected() != "row 09\nrow 10\nrow 11\nrow 12" {
		t.Fatalf("down %q", u.selection.selected())
	}
	u.screen.Width--
	u.frame()
	if u.selection.dragging || u.selection.selected() != "" {
		t.Fatal("stale selection after resize")
	}
}

func TestSelectionGraphemes(t *testing.T) {
	u, clip := mouseApp(t)
	u.push("assistant", "A月👩‍💻e\u0301B")
	original, _, _ := u.frame()
	for _, tt := range []struct {
		start, end int
		want       string
	}{{6, 7, "月👩‍💻"}, {9, 8, "👩‍💻e\u0301"}, {4, 5, "A月"}} {
		mouseAt(u, "down", tt.start, 0)
		mouseAt(u, "move", tt.end, 0)
		rows, _, _ := u.frame()
		mouseAt(u, "up", tt.end, 0)
		if got := clip(); got != tt.want || ansi.Strip(rows[0]) != ansi.Strip(original[0]) || highlighted(rows[0]) != tt.want {
			t.Errorf("cells %d:%d got %q want %q; row %q", tt.start, tt.end, got, tt.want, rows[0])
		}
	}
}

func TestSelectionWrappedTableRow(t *testing.T) {
	u, clip := mouseApp(t)
	u.screen.Width = 32
	u.push("assistant", "| Label | Count |\n|---|---:|\n| Description with averyveryverylongword | 42 |\n| Second | 0 |")
	rows, _, _ := u.frame()
	mouseAt(u, "down", 4, 1)
	mouseAt(u, "up", 31, u.bodyLines-2)
	if got, want := clip(), "Label\tCount\nDescription with averyveryverylongword\t42\nSecond\t0"; got != want {
		t.Errorf("copied %q want %q\n%s", got, want, visibleLines(rows))
	}
}

func TestSelectionWhileStreaming(t *testing.T) {
	u, clip := mouseApp(t)
	u.live = "Some reply"
	u.frame()
	mouseAt(u, "down", 4, 0)
	mouseAt(u, "move", 7, 0)
	u.live += " continues."
	rows, _, _ := u.frame()
	mouseAt(u, "up", 7, 0)
	if clip() != "Some" || highlighted(rows[0]) != "Some" {
		t.Errorf("streaming: %q, selected %q", rows[0], clip())
	}
	u.live = "Different reply."
	rows, _, _ = u.frame()
	if strings.Contains(rows[0], reverse) {
		t.Fatal("kept stale selection on changed text")
	}
}

func TestSelectionWideStyledRow(t *testing.T) {
	u, _ := mouseApp(t)
	u.screen.Width = 151
	const n = 10
	u.push("assistant", strings.Repeat("| Name ", n)+"|\n"+strings.Repeat("|---", n)+"|\n"+strings.Repeat("| **ok** ", n)+"|")
	rows, _, _ := u.frame()
	mouseAt(u, "down", 0, 1)
	mouseAt(u, "move", 150, 3)
	marked, _, _ := u.frame()
	for _, i := range []int{1, 3} {
		if strings.NewReplacer(reverse, "", reverseOff, "").Replace(marked[i]) != rows[i] || strings.Count(marked[i], reverse) != n {
			t.Fatalf("color or style codes duplicated on row %d: %d bytes became %d", i, len(rows[i]), len(marked[i]))
		}
	}
}

func TestSelectionSessionNotice(t *testing.T) {
	u, clip := mouseApp(t)
	t.Setenv("GOHAND_HOME", t.TempDir())
	u.s.ID = "test-session"
	u.submit("/session")
	rows, _, _ := u.frame()
	want := "gohand --resume " + u.s.ID
	for y, row := range rows {
		if x := strings.Index(ansi.Strip(row), want); x >= 0 {
			mouseAt(u, "down", x, y)
			mouseAt(u, "move", x+len(want)-1, y)
			mouseAt(u, "up", x+len(want)-1, y)
			if got := clip(); got != want {
				t.Fatalf("clipboard: %q, want %q", got, want)
			}
			return
		}
	}
	t.Fatal("missing resume command")
}
