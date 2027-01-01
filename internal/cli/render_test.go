package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func screenApp(t *testing.T) *app {
	t.Helper()
	t.Setenv("NO_COLOR", "")
	palette(false)
	u := &app{a: &agent.Agent{}}
	u.screen.Width, u.screen.Height = 82, 35
	u.c.Model, u.c.Effort, u.c.Base = config.PersistentModel, "persistent", config.OpenAI
	u.efforts = []string{"low", "medium", "high", "xhigh", "max", "persistent"}
	return u
}

func visibleLines(rows []string) string {
	lines := make([]string, len(rows))
	for i, line := range rows {
		lines[i] = strings.TrimRight(ansi.Strip(line), " ")
	}
	return strings.Join(lines, "\n")
}

func TestWelcome(t *testing.T) {
	u := screenApp(t)
	u.c.Dir = "/project"
	for _, light := range []bool{false, true} {
		palette(light)
		rows := u.welcome(82)
		want := []string{"  ⣠⣴⣶⣦⣄", "⢠⣾⠟⠉⠉⠉⠻⠃", "⣼⡏", "⢻⣇  ⠸⠿⠿⣿⡟", "⠘⢿⣦⣀⣀⣀⣴⡿⠃", "  ⠙⠻⠿⠟⠋"}
		if len(rows) != len(want) {
			t.Fatal(rows)
		}
		for i, line := range want {
			if !strings.HasPrefix(ansi.Strip(rows[i]), "  "+line) || ansi.StringWidth(mark[i]) != 9 {
				t.Errorf("unexpected mark on row %d: %q", i, rows[i])
			}
		}
		for _, w := range []int{32, 82} {
			view := visibleLines(u.welcome(w))
			if !strings.Contains(view, "GoHand  v"+config.Version) || !strings.Contains(view, "Terminal agent") || strings.Contains(view, "⣼⡏") != (w == 82) {
				t.Fatal(view)
			}
		}
	}
}

func TestThreadedTimeline(t *testing.T) {
	u := screenApp(t)
	u.push("user", "Check the files")
	u.observe("text", Item{"delta": "I’ll check.\n\nHere is **one** file."})
	live := u.conversation()
	u.observe("assistant", Item{"text": u.live})
	if !slices.Equal(live, u.conversation()) {
		t.Fatal("reply moved at end of stream")
	}
	u.observe("tool_start", Item{"name": "bash", "id": "one", "args": Item{"command": "cat f"}})
	if got := visibleLines(u.conversation()); got != visibleLines(live) {
		t.Fatal(got)
	}
	u.observe("tool_end", Item{"id": "one", "result": "ok\n[exit 0, 0.1s]"})
	u.observe("context_edit", Item{"tokens_before": 119000, "tokens_after_est": 109600})
	u.push("assistant", "All done.")
	u.push("receipt", "Worked for 1m 07s")
	u.say("Model  gpt")
	rows := u.conversation()
	const want = ` › Check the files
 │
 ├─ I’ll check.
 │
 │  Here is one file.
 │
 ├─● Read 1 file
 │
 ◆ The model edited its own context · 119.0K → ≈109.6K tokens (-8%)
 │
 ├─ All done.
 │
 ╰─ ✓ Worked for 1m 07s

  Model  gpt`
	if got := visibleLines(rows); got != want {
		t.Fatalf("%s\nwant:\n%s", got, want)
	}
	if ansi.StringWidth(rows[0]) != 82 || !strings.HasPrefix(rows[0], band) || !strings.Contains(rows[2], reset+"I’ll") || !strings.Contains(rows[6], dim+"Read "+bold+"1") || !strings.Contains(rows[8], bold+"The model") || !strings.Contains(rows[12], good+"✓ "+dim+"Worked") {
		t.Fatalf("styles: %q", rows)
	}
}

func TestVimCursorFollowsDraftModeAndFocus(t *testing.T) {
	u := screenApp(t)
	t.Setenv("GOHAND_HOME", t.TempDir())
	u.opts.settings = Item{}
	check := func(want termui.CursorStyle) {
		t.Helper()
		if got := u.cursorStyle(); got != want {
			t.Fatalf("cursor style %d, want %d", got, want)
		}
	}
	check(termui.CursorDefault)
	u.slash("/vim", "")
	check(termui.CursorBar)
	u.key(termui.Esc)
	check(termui.CursorBlock)
	u.key("\x06") // Search has its own input.
	check(termui.CursorDefault)
	u.key(termui.Esc)
	check(termui.CursorBlock)
	u.panel = &termui.Panel{Prompt: true}
	check(termui.CursorDefault)
	u.panel = nil
	u.key("i")
	check(termui.CursorBar)
	u.slash("/vim", "")
	check(termui.CursorDefault)
}

func TestScrolledFrameWithDraft(t *testing.T) {
	u := screenApp(t)
	u.push("user", "Question")
	for i := range 100 {
		u.push("assistant", fmt.Sprint("Update ", i))
	}
	u.scroll = 141
	u.editor.Set("ok so the cli doesnt look visually like the original version: left is original, right is new")
	u.c.Window = 200000
	u.observe("usage", Item{"context": 90000, "auth": "chatgpt"})
	rows, x, y := u.frame()
	want := "  ↓ 141 newer lines · scroll down, PgDn or End\n\n" + strings.Repeat("─", 82) + "\n› ok so the cli doesnt look visually like the original version: left is original,\n  right is new\n" + strings.Repeat("─", 82) + "\n  gpt-6.3-astra · ∞   ? for shortcuts" + strings.Repeat(" ", 33) + "▤ 45%/200k"
	if got := visibleLines(rows[28:]); got != want || x != 14 || y != 32 {
		t.Fatalf("cursor %d,%d, got:\n%s\nwant:\n%s", x, y, got, want)
	}
	u.push("assistant", "newer")
	after, _, _ := u.frame()
	if u.scroll != 143 || rows[0] != after[0] {
		t.Fatalf("scroll moved: %d", u.scroll)
	}
	u.editor.Key(termui.Left)
	u.key(termui.End)
	after, x, y = u.frame()
	if x != 13 || u.scroll != 0 || !strings.Contains(after[32], "right is new") {
		t.Fatalf("End moved the draft: %d,%d, scroll=%d", x, y, u.scroll)
	}
	u.key(termui.End)
	if u.editor.At != len(u.editor.Text) {
		t.Fatal("End did not move to end of draft")
	}
	u.editor.Set("")
	after, x, y = u.frame()
	if x != 2 || y != 32 || u.scroll != 0 || !strings.Contains(after[32], "Ask anything · / commands · @ files") {
		t.Fatal(visibleLines(after))
	}
}

func TestWindowFooter(t *testing.T) {
	u := screenApp(t)
	u.c.Provider, u.c.Tier = config.Responses, "fast"
	for _, tc := range []struct {
		window int
		size   string
	}{
		{272000, "272k"}, {500000, "500k"}, {872000, "872k"}, {1050000, "1.05m"},
		{1024, "1k"}, {2048, "2k"}, {128000, "128k"}, {131072, "128k"}, {256000, "256k"},
		{262144, "256k"}, {524288, "512k"}, {1024000, "1.024m"}, {1048576, "1m"},
		{1572864, "1536k"}, {2097152, "2m"}, {2226, "2226"},
	} {
		u.observe("context_window", Item{"window": tc.window})
		if got := ansi.Strip(u.footer()); !strings.HasSuffix(got, "0%/"+tc.size) || strings.Contains(got, "━") {
			t.Errorf("empty window: %q", got)
		}
	}
	u.c.Window = 872000
	u.s.State.Context = 151000
	for w := 10; w <= 160; w++ {
		u.screen.Width = w
		line := ansi.Strip(u.footer())
		if ansi.StringWidth(line) > w || !strings.Contains(line, "⚡") || !strings.Contains(line, "872k") || strings.Contains(line, "context") {
			t.Fatalf("width %d: %q", w, line)
		}
		if w >= 30 && !strings.Contains(line, " · ∞ · ⚡") {
			t.Errorf("missing effort or speed at width %d: %q", w, line)
		}
		if strings.Contains(line, "━") || w >= 30 && !strings.HasSuffix(line, "17%/872k") {
			t.Errorf("width %d: %q", w, line)
		}
	}
}

func TestDisplayUsesResolvedWindow(t *testing.T) {
	u := screenApp(t)
	t.Setenv("GOHAND_HOME", t.TempDir())
	u.observe("usage", Item{"context": 136000, "auth": "chatgpt"})
	if strings.Contains(u.footer(), "%") || strings.Contains(u.footer(), "context") {
		t.Fatal("display invented a context window:", u.footer())
	}
	u.slash("/usage", "")
	if got := visibleLines(u.conversation()); !strings.Contains(got, "Context "+count(136000)) || strings.Contains(got, " / ") {
		t.Fatal(got)
	}
	u.c.Window = 200000
	if !strings.HasSuffix(ansi.Strip(u.footer()), "68%/200k") {
		t.Fatal(u.footer())
	}
	u.observe("context_edit", Item{"tokens_after_est": 40000})
	if !strings.HasSuffix(ansi.Strip(u.footer()), "20%/200k") || u.s.State.Context != 136000 {
		t.Fatal(u.footer())
	}
	u.observe("compaction", Item{"estimated_tokens_after": 30000})
	if !strings.HasSuffix(ansi.Strip(u.footer()), "15%/200k") {
		t.Fatal(u.footer())
	}
	u.observe("usage", Item{"context": 80000, "cost": .42, "known": true, "auth": "chatgpt"})
	if !strings.HasSuffix(ansi.Strip(u.footer()), "40%/200k · ≈$0.42") {
		t.Fatal(u.footer())
	}
	u.c.Model, u.c.Window = "not-a-known-model", 0
	if strings.Contains(u.footer(), "%") || strings.Contains(u.footer(), "200k") {
		t.Fatal("invented a context window")
	}
}

func TestReplayedTurnEndings(t *testing.T) {
	u := screenApp(t)
	t.Setenv("GOHAND_HOME", t.TempDir())
	s, err := session.Create(u.c, true, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Item{
		{"type": "user", "text": "Question"},
		{"type": "assistant", "text": "Answer"},
		{"type": "finish", "outcome": "replied", "summary": "Answer"},
		{"type": "user", "text": "Next"},
		{"type": "tool_call", "name": "bash", "args": Item{"command": "sleep 30"}},
		{"type": "interrupt"},
		{"type": "finish", "outcome": "interrupted"},
	} {
		if err := s.Append(e.String("type"), e); err != nil {
			t.Fatal(err)
		}
	}
	u.log = s.Visible()
	u.log[0]["timestamp"] = "2026-10-19T14:00:00Z"
	u.log[2]["timestamp"] = "2026-10-19T14:01:07Z"
	got := visibleLines(u.conversation())
	if strings.Count(got, " ╰─ ") != 2 || !strings.Contains(got, " ╰─ ✓ Worked for 1m 07s\n\n › Next") || !strings.Contains(got, "Ran 1 shell command · stopped") || strings.Count(got, "Interrupted") != 1 {
		t.Fatal(got)
	}
}

func TestPromptModesAndSearch(t *testing.T) {
	u := screenApp(t)
	u.editor.Set("!!echo hello")
	rows, x, _ := u.frame()
	if x != 13 || ansi.Strip(rows[32]) != "!! echo hello" || !strings.HasPrefix(rows[31], shellColor) {
		t.Fatal(x, rows[32])
	}
	u.editor.Set("")
	u.push("user", "Where?")
	u.push("assistant", "月 **match** and match")
	u.frame()
	u.key("\x06")
	for _, r := range "match" {
		u.key(string(r))
	}
	rows, x, _ = u.frame()
	if !strings.Contains(rows[34], "2 of 2") || x != 15 || ansi.Strip(rows[2]) != " ├─ 月 match and match" || !strings.Contains(rows[2], underline) {
		t.Fatal(x, rows[2], rows[34])
	}
	u.key(termui.Enter)
	if u.match != 1 {
		t.Fatal(u.match)
	}
	u.key("N")
	if u.match != 2 {
		t.Fatal(u.match)
	}
	u.key(termui.Esc)
	u.key("?")
	rows, x, y := u.frame()
	if x != 2 || y != 21 || !strings.Contains(rows[23], "commands") || !strings.Contains(rows[34], "quit") || !strings.Contains(visibleLines(rows), "context window") {
		t.Fatal(x, y, visibleLines(rows))
	}
}

func TestNarrowAndBusyFrames(t *testing.T) {
	u := screenApp(t)
	u.push("user", "Important")
	u.push("assistant", "## Next\n\nA **long sentence in bold that wraps around** and `some code`.\n\n- first\n- second")
	u.cancel = func() {}
	u.started = time.Now()
	for i, cmd := range []string{"rg one src", "cat a.txt", "ls -la", "go run very_long_script_name.go --with --many --flags", "make one", "make two", "make three"} {
		u.observe("tool_start", Item{"name": "bash", "id": i, "args": Item{"command": cmd}})
		status := "[exit 0, 0.1s]"
		if i >= 3 {
			status = strings.Repeat("fail\n", 20) + "[exit 1, 0.1s]"
		}
		u.observe("tool_end", Item{"id": i, "result": status})
	}
	u.screen.Width = 44
	got := visibleLines(u.conversation())
	if !strings.Contains(got, " ├─● Searched for 1 pattern, read 1 file,\n │  ") || !strings.Contains(got, "4 failed") || strings.Contains(got, "more failed") || strings.Contains(got, "$ make") {
		t.Fatal(got)
	}
	for _, w := range []int{10, 23, 44, 82, 125} {
		u.screen.Width = w
		u.editor.Set(strings.Repeat("月", w))
		rows, x, y := u.frame()
		if x >= w || y >= len(rows) || y < 0 {
			t.Errorf("width %d: %d,%d", w, x, y)
		}
		for _, line := range rows {
			if ansi.StringWidth(line) > w {
				t.Errorf("%d: %q", w, line)
			}
		}
		if !strings.Contains(visibleLines(rows), " ┆\n ● ") {
			t.Error(visibleLines(rows))
		}
	}
}

func TestDraftViewport(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 10
	check := func(at, lines int, want string, wx, wy int) {
		t.Helper()
		u.editor.At = at
		rows, x, y := u.draftRows(lines)
		if got := ansi.Strip(strings.Join(rows, "\n")); got != want || x != wx || y != wy {
			t.Fatalf("at %d: %q cursor %d,%d, want %q cursor %d,%d", at, got, x, y, want, wx, wy)
		}
	}
	const first = "abcdefg界x\n"
	u.editor.Set(first + "12345678")
	check(len(u.editor.Text), 2, "  12345678\n  ", 2, 1)
	check(len(u.editor.Text), 1, "  ", 2, 0)
	check(7, 3, "› abcdefg\n  界x\n  12345678", 9, 0)
	check(len("abcdefg界"), 2, "› abcdefg\n  界x", 4, 1)
	check(len(first), 2, "  界x\n  12345678", 2, 1)
	u.screen.Width = 12
	check(len(first), 2, "› abcdefg界x\n  12345678", 2, 1)

	u.screen.Width = 10
	u.editor.Set("!!1234567z")
	check(1, 2, "!! 1234567\n  z", 1, 0)
	check(2, 2, "!! 1234567\n  z", 3, 0)
	check(9, 2, "!! 1234567\n  z", 2, 1)
	const before = "!a\tb\x1b[31m"
	u.editor.Set(before + "界")
	check(len(before), 2, "! a    b界", 8, 0)
	check(len(u.editor.Text), 2, "! a    b界\n  ", 2, 1)
}

func BenchmarkDraftRedraw(b *testing.B) {
	u := &app{}
	u.screen.Width = 100
	u.editor.Set(strings.Repeat("sample output. \n", 64*1024))
	u.draftRows(12)
	for b.Loop() {
		u.draftRows(12)
	}
}

func TestInlineReferences(t *testing.T) {
	u := screenApp(t)
	const body = "see [Image #1] [A07v2][A07/v2] [A07] [other] [A07v0] [Image #"
	u.editor.Set(body)
	draft, x, y := u.draftRows(3)
	u.push("user", body)
	sent := u.conversation()
	if x != 2+len(body) || y != 0 || visibleLines(draft) != "› "+body || visibleLines(sent) != " › "+body {
		t.Fatalf("cursor %d,%d, draft %q, sent %q", x, y, draft, sent)
	}
	for _, row := range []string{draft[0], sent[0]} {
		for _, ref := range []string{"[Image #1]", "[A07v2]", "[A07/v2]", "[A07]"} {
			if !strings.Contains(row, accent+ref+"\x1b[39m") {
				t.Errorf("missing highlight for %s in %q", ref, row)
			}
		}
		if strings.Count(row, accent+"[") != 4 {
			t.Error(row)
		}
	}
}

func TestWrappedInlineReferences(t *testing.T) {
	u := screenApp(t)
	u.screen.Width = 8
	u.editor.Set("界\n[Image #1]!")
	rows, x, y := u.draftRows(1)
	if x != 7 || y != 0 || !strings.Contains(rows[0], accent+" #1]"+"\x1b[39m!") {
		t.Fatalf("cursor %d,%d: %q", x, y, rows)
	}
	tl := timeline{width: 9}
	tl.message("[Image #1]!")
	if len(tl.rows) != 2 || !strings.Contains(tl.rows[0], accent+"[Image") || !strings.Contains(tl.rows[1], accent+"#1]"+"\x1b[39m!") {
		t.Fatalf("%q", tl.rows)
	}
	if tl.runs[0].text+tl.runs[1].before+tl.runs[1].text != "[Image #1]!" {
		t.Fatal(tl.runs)
	}
}
