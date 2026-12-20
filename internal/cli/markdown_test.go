package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const effortTable = `## Implementation effort

| Component | Estimate |
|---|---:|
| Parallel tool schema and prompt | 30 min |
| Goroutine-based executor | 1–2h |
| Isolate execution from session mutations | 1–2h |
| Cancellation, timeouts and error handling | 1h |
| Concurrent activity rendering in TUI | 2–3h |
| Tests and race detection | 1–2h |
| **Total** | **~1 engineering day** |

Next paragraph.`

func TestMarkdownTable(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", `| Event | Occurrences |
|---|---:|
| Manual compaction | 1 |
| Automatic compaction | 0 |
| Model context edits | 0 |
| User context edits | 0 |`)
	const want = ` ├─ ┌──────────────────────┬─────────────┐
 │  │        Event         │ Occurrences │
 │  ├──────────────────────┼─────────────┤
 │  │ Manual compaction    │           1 │
 │  ├──────────────────────┼─────────────┤
 │  │ Automatic compaction │           0 │
 │  ├──────────────────────┼─────────────┤
 │  │ Model context edits  │           0 │
 │  ├──────────────────────┼─────────────┤
 │  │ User context edits   │           0 │
 │  └──────────────────────┴─────────────┘`
	for _, theme := range []string{"dark", "light", "plain"} {
		if theme == "plain" {
			t.Setenv("NO_COLOR", "1")
		}
		palette(theme == "light")
		rows := u.conversation()
		if got := visibleLines(rows); got != want {
			t.Fatalf("%s:\n%s\nwant:\n%s", theme, got, want)
		}
		if !strings.Contains(rows[1], bold) || !strings.Contains(rows[0], rule+"┌") || !strings.Contains(rows[3], rule+"│") {
			t.Fatalf("table styles: %q", rows)
		}
		if theme == "plain" && strings.Contains(strings.Join(rows, ""), "[38;") {
			t.Fatalf("colored table under NO_COLOR: %q", rows)
		}
	}
}

func TestMarkdownTableWrap(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", effortTable)
	for _, width := range []int{82, 44, 82} {
		u.screen.Width = width
		rows := u.conversation()
		view := visibleLines(rows)
		if !strings.HasPrefix(view, " ├─ Implementation effort\n │\n │  ┌") || !strings.HasSuffix(view, "┘\n │\n │  Next paragraph.") || strings.ContainsAny(view, "|*#") {
			t.Fatal(view)
		}
		if strings.Count(view, "┼") != 7 || !strings.Contains(strings.Join(rows, ""), bold+"Total") {
			t.Fatal(view)
		}
		var components, estimates []string
		for _, line := range rows[2 : len(rows)-2] {
			if ansi.StringWidth(line) > width || ansi.StringWidth(line) != ansi.StringWidth(rows[2]) {
				t.Fatalf("misaligned row: %q\n%s", line, view)
			}
			cols := strings.Split(strings.TrimPrefix(ansi.Strip(line), rest), "│")
			if len(cols) != 4 || strings.Contains(cols[1], "Component") {
				continue
			}
			components = append(components, strings.Fields(cols[1])...)
			estimates = append(estimates, strings.Fields(cols[2])...)
		}
		if !strings.Contains(strings.Join(components, " "), "Cancellation, timeouts and error handling") || strings.Join(estimates, " ") != "30 min 1–2h 1–2h 1h 2–3h 1–2h ~1 engineering day" {
			t.Fatal(view)
		}
	}
}

func TestMarkdownCacheWhileStreaming(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", "First `reply`.")
	u.frame()
	first := u.markdown.replies[0].rows
	for _, part := range strings.SplitAfter(effortTable, "\n") {
		u.observe("text", Item{"delta": part})
		u.frame()
		if len(u.markdown.replies) != 1 || &first[0] != &u.markdown.replies[0].rows[0] {
			t.Fatal("kept partial replies or rebuilt completed ones")
		}
	}
	before := slices.Clone(u.conversation())
	u.observe("assistant", Item{"text": effortTable})
	u.editor.Set("next question")
	after := u.conversation()
	if !slices.Equal(before, after) || len(u.markdown.replies) != 2 || u.markdown.stream.head.source != "" {
		t.Fatal("finishing a stream changed the layout or retained the preview")
	}
	last := u.markdown.replies[1].rows
	u.push("notice", "done")
	u.frame()
	if &last[0] != &u.markdown.replies[1].rows[0] {
		t.Fatal("rebuilt completed reply")
	}
	u.screen.Width = 44
	u.frame()
	if len(u.markdown.replies[1].rows) <= len(last) {
		t.Fatal("stale table after resize")
	}
	u.reloadHistory()
	if len(u.markdown.replies) != 0 {
		t.Fatal("previous session retained")
	}
}

func TestMarkdownThemes(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", "See `f`.\n\n```go\nfunc f() string {\n    return \"x\" // why\n}\n```")
	dark := strings.Join(u.conversation(), "\n")
	palette(true)
	light := strings.Join(u.conversation(), "\n")
	t.Setenv("NO_COLOR", "1")
	palette(false)
	plain := strings.Join(u.conversation(), "\n")
	for _, view := range []string{dark, light, plain} {
		if ansi.Strip(view) != " ├─ See f.\n │\n │  func f() string {\n │      return \"x\" // why\n │  }" || strings.Contains(view, "[48;") {
			t.Errorf("unexpected code layout %q", view)
		}
	}
	if !strings.Contains(dark, "[38;5;111mf") || !strings.Contains(dark, "[38;5;141mfunc") || !strings.Contains(light, "[38;5;26mf") || !strings.Contains(light, "[38;5;63mfunc") || strings.Contains(plain, "[38;") {
		t.Fatalf("%q\n%q\n%q", dark, light, plain)
	}
}

func TestMarkdownFormatting(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", "# Heading\n\n- [x] first\n- [ ] second\n\n~~old~~ and *new*\n\n> An idea\n\n---\n\n```go\n// greet\n```")
	rows := u.conversation()
	const want = ` ├─ Heading
 │
 │  [x] first
 │  [ ] second
 │
 │  old and new
 │
 │  ▌ An idea
 │
 │  ---
 │
 │  // greet`
	got := visibleLines(rows)
	if got != want || !strings.Contains(rows[5], "\x1b[9mold") || len(rows[7]) > 90 {
		t.Fatalf("%s\n%q", got, rows)
	}
}

func TestMarkdownContentSafety(t *testing.T) {
	u := screenApp(t)
	body := "[Docs](https://example.test/guide) and ![chart](chart.png)\n\n\x1b]52;c;secret\a\x1b[2JOK &#27;[2Jsafe &#27;[8mvisible&#27;[0m\n\n```text\n| key | value |\n|---|---|\n| 月 | 🌐 |\n```"
	u.push("assistant", body)
	rows := u.conversation()
	plain := visibleLines(rows)
	if !strings.Contains(plain, "Docs (https://example.test/guide) and chart (chart.png)") || !strings.Contains(plain, "OK safe visible") || !strings.Contains(plain, "|---|---|") || !strings.Contains(plain, "| 月 | 🌐 |") {
		t.Fatal(plain)
	}
	if u.log[0].String("text") != body {
		t.Fatal("renderer changed the stored response")
	}
	for _, line := range rows {
		if strings.ContainsAny(sgr.ReplaceAllString(line, ""), "\x1b\a\r") || strings.Contains(line, "[8m") || strings.Contains(line, "secret") {
			t.Errorf("unexpected terminal control %q", line)
		}
	}
}

func BenchmarkMarkdownTable(b *testing.B) {
	palette(false)
	for _, name := range []string{"render", "cached"} {
		b.Run(name, func(b *testing.B) {
			var m markdownCache
			m.lines(0, effortTable, 78)
			b.ReportAllocs()
			for b.Loop() {
				if name == "render" {
					delete(m.replies, 0)
				}
				m.lines(0, effortTable, 78)
			}
		})
	}
}

func TestMarkdownTableCells(t *testing.T) {
	u := screenApp(t)
	source := "Before.\n\n| Left | Middle | Right |\n|:---|:---:|---:|\n" +
		"| a\\|b | 月 | **100%** |\n| `a\\*b` | 🌐 | 2 |\n\n" +
		"Between.\n\n| Link | Value |\n|---|---|\n" +
		"| [Docs](https://example.test) | &amp;lt; |\n" +
		"| &#27;[2Jsafe | end |\n\nAfter."
	u.push("assistant", source)
	rows := u.conversation()
	view := visibleLines(rows)
	for _, part := range []string{"Before.\n │\n │  ┌", "│ a|b  │   月   │  100% │", `│ a\*b │   🌐   │     2 │`, "┘\n │\n │  Between.\n │\n │  ┌", "Docs (https://example.test)", "&lt;", "safe", "┘\n │\n │  After."} {
		if !strings.Contains(view, part) {
			t.Errorf("missing %q in:\n%s", part, view)
		}
	}
	if got := strings.Join(rows, "\n"); !strings.Contains(got, bold+"100%") || strings.ContainsAny(sgr.ReplaceAllString(got, ""), "\x1b\a\r") {
		t.Fatalf("unexpected cell styling: %q", got)
	}
	if u.log[0].String("text") != source {
		t.Fatal("renderer changed the stored response")
	}
}

func TestMarkdownTableTinyWidths(t *testing.T) {
	u := screenApp(t)
	u.push("assistant", "| Step | Count | Status |\n|---|---:|---|\n| Read | 123 | Done |\n| Test | 42 | OK |")
	for _, width := range []int{10, 14, 17, 24, 32, 82} {
		u.screen.Width = width
		rows := u.conversation()
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("overflow at width %d:\n%s", width, visibleLines(rows))
			}
		}
		if width <= 17 {
			view := strings.Join(strings.Fields(strings.ReplaceAll(visibleLines(rows), rest, " ")), " ")
			status := "Status: "
			if width == 10 {
				status = "Status "
			}
			for _, part := range []string{"Step: Read", "Count: 123", status + "Done", "Step: Test", "Count: 42", status + "OK"} {
				if !strings.Contains(view, part) {
					t.Fatalf("missing %q at width %d:\n%s", part, width, visibleLines(rows))
				}
			}
		}
	}
}

func TestMarkdownTableClippedBorder(t *testing.T) {
	palette(false)
	var m markdownCache
	const source = "| A | B | C | D |\n|---|---|---|---|\n| orange | yellow | purple | **violet** |"
	for width := 32; width <= 37; width++ {
		reply := m.lines(0, source, width)
		for _, row := range reply.rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("overflow at width %d:\n%s", width, visibleLines(reply.rows))
			}
		}
		s := selection{runs: reply.runs, tip: cell{len(reply.rows), 0}}
		if got := s.selected(); got != "A\tB\tC\tD\norange\tyellow\tpurple\tviolet" {
			t.Fatalf("width %d copied %q:\n%s", width, got, visibleLines(reply.rows))
		}
	}
}

func TestMarkdownTableClippedBorderFallback(t *testing.T) {
	palette(false)
	var m markdownCache
	const source = "| A | B | C | D |\n|---|---|---|---|\n| red | tan | sky | ink |"
	reply := m.lines(0, source, 23)
	if got := visibleLines(reply.rows); got != "A: red\nB: tan\nC: sky\nD: ink" {
		t.Fatalf("missing fields after stacking clipped table:\n%s", got)
	}
}
