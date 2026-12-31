package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/mermaid"
)

const readyFlow = "```mermaid\nflowchart LR\nA[Ready] --> B[Review]\n```"

func TestMermaidReply(t *testing.T) {
	u := screenApp(t)
	const body = "Before\n\n~~~Mermaid\ngraph TD\nA --> B\n~~~\n\nAfter"
	var m markdownCache
	reply := m.lines(0, body, 54)
	if got := visibleLines(reply.rows); !strings.HasPrefix(got, "Before\n\n") || strings.Contains(got, "graph TD") || !strings.HasSuffix(got, "\n\nAfter") || reply.source != body {
		t.Fatal(got)
	}
	u.observe("assistant", Item{"text": readyFlow})
	if got := visibleLines(u.conversation()); !strings.Contains(got, "Ready") || !strings.Contains(got, "Review") || strings.Contains(got, "flowchart") || u.log[0].String("text") != readyFlow {
		t.Fatal(got)
	}
}

func TestMermaidStream(t *testing.T) {
	screenApp(t)
	var m markdownCache
	body := "Intro\n\n```mermaid\ngraph TD\nA --> B\nB --> C\nC --> D\nD --> E\n"
	for _, suffix := range []string{"", "`", "``", "```", "```\n", "```\n\nTail"} {
		reply := checkPreview(t, &m, body+suffix, body+suffix, 40)
		got := visibleLines(reply.rows)
		if strings.Contains(got, "┌") != strings.HasPrefix(suffix, "```") {
			t.Fatalf("suffix %q: %s", suffix, got)
		}
	}
}

// The renderer owns syntax, limits and layout. GoHand should display its
// output verbatim or keep the source when it declines to render.
func TestMermaidRendererContract(t *testing.T) {
	screenApp(t)
	var chain strings.Builder
	chain.WriteString("graph TD\n" + strings.Repeat("%% comment\n", 400))
	for i := 1; i < 72; i++ {
		fmt.Fprintf(&chain, "N%d --> N%d\n", i-1, i)
	}
	for _, source := range []string{
		chain.String(),
		"graph LR; A -->|pass| B --> C",
		"graph TD\nA[répété] %% e\u0301",
		"graph TD\nA -->|read| B\nA -->|write| B",
		"flowchart RL\nA[Client application] <--> B[Backend server]",
		"sequenceDiagram\nactor User\nUser->>A: hi\nNote over User,A: yes",
		"erDiagram\nTICKET ||--o{ CHANGE : has",
		"stateDiagram-v2\n[*] --> Idle\nIdle --> Busy: request",
		"classDiagram\nAnimal <|-- Dog",
	} {
		var m markdownCache
		body := "```mermaid\n" + source + "\n```"
		for _, width := range []int{80, 20, 80} {
			art, ok := mermaid.Render(source, mermaid.Options{MaxWidth: width, TryAlternate: true})
			want := strings.Trim(strings.Join(art.PlainLines, "\n"), "\n")
			if !ok {
				want = visibleLines(m.lines(1, strings.Replace(body, "mermaid", "text", 1), width).rows)
				if art.RequiredWidth > 0 {
					note := fmt.Sprintf("Diagram too wide (%d columns required, %d available)", art.RequiredWidth, width)
					want += "\n" + visibleLines(m.lines(2, note, width).rows)
				}
			}
			reply := m.lines(0, body, width)
			if got := visibleLines(reply.rows); got != want || reply.source != body {
				t.Fatalf("width %d, %.50q: got %.120q, want %.120q", width, source, got, want)
			}
			for _, row := range reply.rows {
				if ansi.StringWidth(row) > width {
					t.Fatalf("%d: %q", width, row)
				}
			}
		}
	}
}

func TestMermaidSourceFallback(t *testing.T) {
	screenApp(t)
	var m markdownCache
	for _, body := range []string{
		"> ```mermaid\n> graph LR\n> A --> B\n```go\nnext\n```",
		"```mermaid\nunknownDiagram\nexample\n```",
		"```mermaid\ngraph TD\nA[re\u0301pe\u0301te\u0301]\n```",
		"```mermaid\ngraph TD\nA -->|\"re&#769;pe&#769;te&#769;\"| B\n```",
		"```mermaid\ngraph LR\nA --> B\n",
		"```mermaid\nsequenceDiagram\nDev->>Agent: " + strings.Repeat("long ", 15) + "\n```",
	} {
		got := visibleLines(m.lines(0, body, 40).rows)
		want := visibleLines(m.lines(1, strings.Replace(body, "mermaid", "text", 1), 40).rows)
		if strings.Contains(body, "sequenceDiagram") {
			want += "\nDiagram too wide (85 columns required,\n40 available)"
		}
		if got != want || strings.Contains(got, "┌") {
			t.Errorf("got %q, want source %q", got, want)
		}
	}
}

func TestMermaidMixedMarkdown(t *testing.T) {
	screenApp(t)
	const body = "> ```mermaid\n> graph LR\n> A --> B\n> ```\n\n" +
		"| Key | Value |\n|---|---|\n| one | 1 |\n\n" + readyFlow + "\n\n**Done**"
	var m markdownCache
	reply := checkPreview(t, &m, body, body, 50)
	got := visibleLines(reply.rows)
	if !strings.Contains(got, "▌ ┌") || !strings.Contains(got, "Ready ├") || !strings.HasSuffix(got, "Done") {
		t.Fatal(got)
	}
	sel := selection{runs: reply.runs, tip: cell{len(reply.rows), 0}}
	if s := sel.selected(); !strings.Contains(s, "Key\tValue\none\t1") || !strings.Contains(s, "Ready ├") {
		t.Fatal(s)
	}
}

func TestMermaidTableClipboard(t *testing.T) {
	screenApp(t)
	const body = "```mermaid\ngraph TD\nA --> B\n```\n\n| A |\n|---|\n| B |"
	var m markdownCache
	reply := checkPreview(t, &m, body, body, 50)
	sel := selection{runs: reply.runs, tip: cell{len(reply.rows), 0}}
	if got := sel.selected(); !strings.HasPrefix(strings.TrimSpace(got), "┌───┐") || !strings.HasSuffix(got, "\nA\nB") {
		t.Fatalf("selection: %q", got)
	}
}

func TestMermaidTerminalWidth(t *testing.T) {
	const source = "flowchart LR; A[\u3164\u3164\u3164] --> B"
	for _, width := range []int{13, 14, 16} {
		grid, required := renderMermaid(source, width)
		if required != 0 || !strings.Contains(grid, "▼") {
			t.Fatalf("width %d: required %d, grid %q", width, required, grid)
		}
		for _, row := range strings.Split(grid, "\n") {
			if ansi.StringWidth(row) > width {
				t.Fatal(row)
			}
		}
	}
	if grid, required := renderMermaid(source, 8); grid != "" || required != 9 {
		t.Fatalf("got %q, required %d", grid, required)
	}
}

func TestMermaidWideSequenceSkipsDrawing(t *testing.T) {
	body := "sequenceDiagram\nA->>B: " + strings.Repeat("x", 96) + "\n" + strings.Repeat("A->>B: y\n", 31)
	layout := testing.AllocsPerRun(3, func() {
		mermaid.Render(body, mermaid.Options{MaxWidth: 80, TryAlternate: true})
	})
	cli := testing.AllocsPerRun(3, func() {
		if grid, required := renderMermaid(body, 80); grid != "" || required != 104 {
			t.Fatalf("got %q, required %d", grid, required)
		}
	})
	// Allow CLI overhead but not the cost of building and measuring every row.
	if cli > 2*layout {
		t.Fatalf("wide sequence: %.0f CLI allocations vs %.0f for layout alone", cli, layout)
	}
}

func BenchmarkMermaidWideSequenceFallback(b *testing.B) {
	body := "sequenceDiagram\nA->>B: " + strings.Repeat("x", 1300) + "\n" + strings.Repeat("A->>B: y\n", 511)
	b.ReportAllocs()
	for b.Loop() {
		if grid, required := renderMermaid(body, 80); grid != "" || required != 1308 {
			b.Fatalf("got %q, required %d", grid, required)
		}
	}
}

func BenchmarkMermaidFallback(b *testing.B) {
	for _, n := range []int{1024, 2048, 4096} {
		b.Run(fmt.Sprintf("%dKiB", 2*n/1024), func(b *testing.B) {
			body := strings.Repeat("z", n) + strings.Repeat("\n", n)
			b.ReportAllocs()
			for b.Loop() {
				if grid, _ := renderMermaid(body, 80); grid != "" {
					b.Fatal("expected source fallback")
				}
			}
		})
	}
}

func TestMermaidResizeHint(t *testing.T) {
	for _, tc := range []struct {
		source   string
		required int
	}{
		{"flowchart TD\nA[x\u3164\u3164x]", 8},
		{"flowchart TD\nA[\"x&#x3164;&#x3164;x\"]", 8},
		{"sequenceDiagram\nparticipant A as x\tx", 10},
		{"flowchart LR; A[abc" + strings.Repeat("\u3164", 5) + "] --> B[longname]", 16},
	} {
		for w := 1; w <= tc.required; w++ {
			grid, hint := renderMermaid(tc.source, w)
			if w < tc.required && (grid != "" || hint != tc.required) || w == tc.required && grid == "" {
				t.Fatalf("width %d: hint %d want %d grid %q", w, hint, tc.required, grid)
			}
		}
	}
}
