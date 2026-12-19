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
	u.push("assistant", effortTable)
	for _, width := range []int{82, 44, 82} {
		u.screen.Width = width
		rows := u.conversation()
		view := visibleLines(rows)
		if !strings.HasPrefix(view, " ├─ Implementation effort\n │\n │   Component") || !strings.HasSuffix(view, " │\n │  Next paragraph.") || strings.ContainsAny(view, "|*#") {
			t.Fatal(view)
		}
		header, _, ok := strings.Cut(strings.TrimPrefix(ansi.Strip(rows[2]), rest), "│")
		if !ok || !strings.Contains(rows[3], "┼") || !strings.Contains(rows[len(rows)-3], bold+"Total") {
			t.Fatal(view)
		}
		var components, estimates []string
		for _, line := range rows[4 : len(rows)-2] {
			left, right, ok := strings.Cut(strings.TrimPrefix(ansi.Strip(line), rest), "│")
			if !ok || ansi.StringWidth(left) != ansi.StringWidth(header) || ansi.StringWidth(line) > width {
				t.Fatal(view)
			}
			if strings.TrimSpace(right) != "" && ansi.StringWidth(line) != width-1 {
				t.Errorf("misaligned estimate: %q", line)
			}
			components = append(components, strings.Fields(left)...)
			estimates = append(estimates, strings.Fields(right)...)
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
		if len(u.markdown.replies) != 2 || &first[0] != &u.markdown.replies[0].rows[0] {
			t.Fatal("kept partial replies or rebuilt completed ones")
		}
	}
	before := u.conversation()
	last := u.markdown.replies[1].rows
	u.observe("assistant", Item{"text": effortTable})
	u.editor.Set("next question")
	after := u.conversation()
	if !slices.Equal(before, after) || &last[0] != &u.markdown.replies[1].rows[0] {
		t.Fatal("finishing a stream rebuilt the reply")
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
	u.push("assistant", "See `f`.\n\n```python\ndef f():\n    return 'x'  # why\n```")
	dark := strings.Join(u.conversation(), "\n")
	palette(true)
	light := strings.Join(u.conversation(), "\n")
	t.Setenv("NO_COLOR", "1")
	palette(false)
	plain := strings.Join(u.conversation(), "\n")
	for _, view := range []string{dark, light, plain} {
		if ansi.Strip(view) != " ├─ See f.\n │\n │  def f():\n │      return 'x'  # why" || strings.Contains(view, "[48;") {
			t.Errorf("unexpected code layout %q", view)
		}
	}
	if !strings.Contains(dark, "[38;5;111mf") || !strings.Contains(dark, "[38;5;141mdef") || !strings.Contains(light, "[38;5;26mf") || !strings.Contains(light, "[38;5;63mdef") || strings.Contains(plain, "[38;") {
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
