package cli

import (
	"slices"
	"strings"
	"testing"
)

// Compare selection coordinates as well as ANSI rows. A correct-looking
// preview can still copy soft wraps, gutters or table borders by mistake.
func checkPreview(t *testing.T, m *markdownCache, source, shown string, width int) renderedReply {
	t.Helper()
	got := m.streaming(0, source, width)
	var final markdownCache
	want := final.lines(0, shown, width)
	if !slices.Equal(got.rows, want.rows) || !slices.Equal(got.runs, want.runs) {
		t.Fatalf("stream %q, settled %q:\n got %q\nwant %q\nruns %v vs %v", source, m.stream.head.source, got.rows, want.rows, got.runs, want.runs)
	}
	return got
}

func TestMarkdownStreamBoundaries(t *testing.T) {
	screenApp(t)
	for _, body := range []string{
		"# Heading\n\nFirst paragraph.\n\nSecond paragraph that wraps.",
		"Title\n==\n\nOne\n#tag\n\n---\n\ntext",
		"1. one\n\n2. two\n   - child\n\n    more\n\nend",
		"> quote\n>\n> more\n\nnext\n\n    indented\n\n    code",
		"term\n: first\n\nsecond\n: definition\n\nnext",
		"before\n\n<div>hi</div>\n\nafter\n\nend",
		"```go\n// comment\n```\n\n<div>text</div>\n",
		"> quote\n|k|v|\n|-|-|\n|1|2|\n\nnext",
		"[Docs][id]\n\nintervening text\n\n[id]: https://go.dev\n\nlast",
		"first\tline\n\n\x1b]0;title\x07safe\n\nnext",
	} {
		var m markdownCache
		for i := 1; i <= len(body); i++ {
			checkPreview(t, &m, body[:i], body[:i], 18)
		}
	}
}

func TestMarkdownStreamReusesSettledBlocks(t *testing.T) {
	screenApp(t)
	var m markdownCache
	const head = "# Heading\n\n**Done** with `code`.\n\n"
	checkPreview(t, &m, head+"live", head+"live", 32)
	if m.stream.head.source != head || len(m.stream.head.rows) == 0 {
		t.Fatalf("did not cache complete blocks: %q", m.stream.head.source)
	}
	first := &m.stream.head.rows[0]
	body := head + "live updates"
	checkPreview(t, &m, body, body, 32)
	if first != &m.stream.head.rows[0] || len(m.replies) != 0 {
		t.Fatal("rebuilt settled rows or stored a preview in history")
	}
	checkPreview(t, &m, body, body, 10)
	palette(true)
	checkPreview(t, &m, body, body, 10)
	checkPreview(t, &m, "replacement", "replacement", 10)
}

func TestMarkdownStreamInlinePreview(t *testing.T) {
	u := screenApp(t)
	for _, tc := range []struct{ part, closer string }{
		{"See **bold", "**"}, {"Call `func", "`"}, {"See [docs](https://go.dev", ")"},
		{"Code: `[x](y`", ""}, {"![image](url", ""}, {`escaped \**text`, ""},
		{"```text\n**literal", ""}, {"- list\n- **next", "**"},
	} {
		var m markdownCache
		body := "**Start**\n\n" + tc.part
		checkPreview(t, &m, body, body+tc.closer, 48)
		checkPreview(t, &m, body+tc.closer, body+tc.closer, 48)
	}
	const unfinished = "Intro\n\n**unfinished"
	u.observe("text", Item{"delta": unfinished})
	if strings.Contains(visibleLines(u.conversation()), "**") || u.live != unfinished {
		t.Fatal("expected display-only emphasis")
	}
	u.observe("assistant", Item{"text": unfinished})
	if !strings.Contains(visibleLines(u.conversation()), "**unfinished") || u.log[0].String("text") != unfinished {
		t.Fatal("preview leaked into the final reply")
	}
}

func TestMarkdownStreamTable(t *testing.T) {
	screenApp(t)
	var m markdownCache
	const start = "## List\n\n| Key | Value |\n|---|---|\n| one | 1 |\n"
	for _, partial := range []string{"|", "| another |", "| another | **long"} {
		checkPreview(t, &m, start+partial, start, 24)
	}
	const table = start + "| another | **long text** |"
	checkPreview(t, &m, table, table, 24)
	reply := checkPreview(t, &m, table+"\n\nend", table+"\n\nend", 24)
	sel := selection{runs: reply.runs, tip: cell{len(reply.rows), 0}}
	if got := sel.selected(); !strings.Contains(got, "Key\tValue\none\t1\nanother\tlong text") {
		t.Fatal(got)
	}
	const literal = "```text\n" + start + "| unfinished"
	checkPreview(t, &m, literal, literal, 24)
}

func TestMarkdownStreamTableRows(t *testing.T) {
	screenApp(t)
	const start = "## List\n\n| Fruit | Count | Notes |\n|:---|---:|:---:|\n| apple | 1 | some value |\n"
	for _, width := range []int{78, 30, 14} {
		var m markdownCache
		body := start
		checkPreview(t, &m, body, body, width)
		if width == 78 && m.stream.table.header == "" {
			t.Fatal("did not cache a natural-width grid")
		}
		for _, delta := range []string{
			"| 月 | **2** | a\\|b |", "\n", "| pear | 3 | `code` |\n| kiwi | 4 | |\n",
			"| pineapple | 123456 | longer than before |\n", "| plum | 5 | 🌐 |\n",
		} {
			body += delta
			checkPreview(t, &m, body, body, width)
		}
		checkPreview(t, &m, body+"| fig | 6 | ok |\n| next", body+"| fig | 6 | ok |\n", width)
		body += "| fig | 6 | ok |\n| next | 7 | text |\n"
		checkPreview(t, &m, body, body, width)
		checkPreview(t, &m, body+"\n", body+"\n", width)
		checkPreview(t, &m, body+"\n| not a row |", body+"\n| not a row |", width)
	}
}

func TestMarkdownStreamTableSelectionFallback(t *testing.T) {
	screenApp(t)
	// The terminal filter can drop a zero-width character from a grid
	// line. Selection then falls back to ordinary text for the remaining rows.
	const head = "| Key | Value |\n|---|---|\n"
	const row = "| a | 1 |\n"
	const hidden = "| \u200b | 2 |\n"
	for _, first := range []string{row, hidden} {
		var m markdownCache
		body := head + first
		checkPreview(t, &m, body, body, 50)
		body += hidden
		checkPreview(t, &m, body, body, 50)
		checkPreview(t, &m, body+row, body+row, 50)
	}
}

func TestMarkdownStreamTableBecomesReference(t *testing.T) {
	screenApp(t)
	for _, indent := range []string{"", "  "} {
		var m markdownCache
		body := indent + "[Label | ID\n---|---\n| apple | 1 |\n"
		checkPreview(t, &m, body, body, 50)
		body += "|]: x\n"
		checkPreview(t, &m, body, body, 50)
	}
}

func TestMarkdownStreamTableLinks(t *testing.T) {
	screenApp(t)
	const head = "| Link | Index |\n|---|---|\n| [one](https://one.test) | 1 |\n"
	for _, suffix := range []string{
		"| [two](https://two.test) | 2 |\n",
		"| &#27;[2Jsafe | 3 |\n",
		"| [three][id] | 3 |\n\n[id]: https://three.test\n",
	} {
		var m markdownCache
		checkPreview(t, &m, head, head, 78)
		checkPreview(t, &m, head+suffix, head+suffix, 78)
	}
}

func TestMarkdownStreamFence(t *testing.T) {
	for _, mode := range []string{"", "1"} {
		t.Setenv("NO_COLOR", mode)
		palette(false)
		var m markdownCache
		body := "# Demo\n\n```go\n" + strings.Repeat("func fn() string { return `hi` }\n", 70)
		checkPreview(t, &m, body, body, 18)
		if m.stream.code.from == 0 {
			t.Fatal("did not cache completed lines of an open fence")
		}
		for _, delta := range []string{
			"func f", "() {}\n\n", strings.Repeat("// abc\n", 6), "// note",
			"\n/*\n", strings.Repeat("text\n", 6), "*/\n",
			"return `start\n1\n2\n3\n4\n5", "\nend`\n", "`", "``", "\n\nAfter",
		} {
			body += delta
			checkPreview(t, &m, body, body, 18)
		}
	}
}

func BenchmarkMarkdownStream(b *testing.B) {
	palette(false)
	for _, tc := range []struct{ name, prefix string }{
		{"prose", strings.Repeat("A **complete** paragraph.\n\n", 200)},
		{"code", "```go\n" + strings.Repeat("func fn() string { return `hi` }\n", 200)},
		{"table", "| A | B |\n|---|---|\n" + strings.Repeat("| apple | 1 |\n", 200) + "| "},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var m markdownCache
			const line = "typing another line"
			source := tc.prefix + line
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				m.streaming(0, source[:len(tc.prefix)+1], 78)
				b.StartTimer()
				for i := 2; i <= len(line); i++ {
					m.streaming(0, source[:len(tc.prefix)+i], 78)
				}
			}
		})
	}
}

func BenchmarkMarkdownStreamTableRows(b *testing.B) {
	palette(false)
	const head = "| A | B | C |\n|---|---|---|\n"
	const row = "| apple | 1 | some value |\n"
	source := head + strings.Repeat(row, 100)
	b.ReportAllocs()
	for b.Loop() {
		var m markdownCache
		for end := len(head) + len(row); end <= len(source); end += len(row) {
			m.streaming(0, source[:end], 78)
		}
	}
}
