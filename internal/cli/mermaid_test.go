package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const readyFlow = "```mermaid\nflowchart LR\nA[Ready] --> B[Review]\n```"

func TestMermaidReply(t *testing.T) {
	u := screenApp(t)
	for _, tc := range []struct{ source, label string }{
		{readyFlow, "Ready"},
		{"```mermaid\nsequenceDiagram\nparticipant D as Database\nAgent->>D: save\nD-->>Agent: saved\n```", "Database"},
		{"```mermaid\ngraph LR\nFoo --o Door\n```", "Door"},
		{"```mermaid\ngraph TD\nA{Tests pass?} -->|yes| B[Review]\nB --> A\n```", "yes"},
		{"```mermaid\ngraph LR\nA --> B --> C\n```", "C"},
		{"~~~Mermaid\ngraph TD\nA --> B\n~~~", "A"},
		{"```mermaid\nsequenceDiagram\nAgent->>Dev: Ready?\n```", "Ready?"},
		{"```mermaid\nerDiagram\nTICKET ||--o{ CHANGE : has\n```", "TICKET"},
		{"```mermaid\nerDiagram\nCUSTOMER ||--o{ ORDER : places\nCUSTOMER {\nstring name PK\n}\n```", "name"},
	} {
		body := "Before\n\n" + tc.source + "\n\nAfter"
		var m markdownCache
		reply := m.lines(0, body, 54)
		got := visibleLines(reply.rows)
		if !strings.HasPrefix(got, "Before\n\n") || !strings.ContainsAny(got, "┌╭") || !strings.Contains(got, tc.label) || !strings.HasSuffix(got, "\n\nAfter") || reply.source != body {
			t.Fatalf("%q rendered as:\n%s", tc.source, got)
		}
	}
	u.observe("assistant", Item{"text": readyFlow})
	if got := visibleLines(u.conversation()); !strings.Contains(got, "Ready ├") || !strings.Contains(got, "Review │") || u.log[0].String("text") != readyFlow {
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

func TestMermaidWidth(t *testing.T) {
	screenApp(t)
	var m markdownCache
	for _, width := range []int{50, 23, 22, 16, 50} {
		reply := m.lines(0, readyFlow, width)
		got := visibleLines(reply.rows)
		if strings.Contains(got, "┌") != (width >= 23) || (width < 23 && !strings.Contains(got, "flowchart")) {
			t.Fatalf("width %d: %s", width, got)
		}
		for _, row := range reply.rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("%d: %q", width, row)
			}
		}
	}
}

func TestMermaidSourceFallback(t *testing.T) {
	screenApp(t)
	var m markdownCache
	for _, body := range []string{
		"> ```mermaid\n> graph LR\n> A --> B\n```go\nnext\n```",
		"```mermaid\nerDiagram\ngraph TD\nA-->B\n```",
		"```mermaid\nsequenceDiagram\ngraph TD\nA-->B\n```",
		"```mermaid\ngraph TD\nA-->B\nerDiagram\n```",
		"```mermaid\nerDiagram\nA ||--o{ B : has\nnotes here\n```",
		"```mermaid\nerDiagram\nDROP TABLE\nfoo bar\n```",
		"```mermaid\nerDiagram\nsee README\n```",
		"```mermaid\nsequenceDiagram\nA->>B: Ping;B-->>A: Pong\n```",
		"```mermaid\ngraph TD\nA -->|read| B\nA -->|write| B\nA -->|delete| B\n```",
		"```mermaid\nerDiagram\nITEM {\n" + strings.Repeat("string field\n", 9) + "}\n```",
		"```mermaid\nsequenceDiagram\nA<<->>B: Ping\n```",
		"```mermaid\ngantt\ntitle Example\n```",
		"```mermaid\ngraph BAD\nA --> B\n```",
		"```mermaid\ngraph TD\n```",
		"```mermaid\ngraph LR\nA --> B\n",
		"```mermaid\nsequenceDiagram\nDev->>Agent: " + strings.Repeat("long ", 15) + "\n```",
		"```mermaid\ngraph TD\n" + strings.Repeat("A --> B\n", 65) + "```",
		"```mermaid\ngraph LR\n" + strings.Repeat("A --> ", 65) + "B\n```",
	} {
		got := visibleLines(m.lines(0, body, 40).rows)
		want := visibleLines(m.lines(1, strings.Replace(body, "mermaid", "text", 1), 40).rows)
		if got != want || strings.Contains(got, "┌") {
			t.Fatalf("got %q, want source %q", got, want)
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

func TestMermaidGraphFallback(t *testing.T) {
	wide := "graph TD\nA-->B-->C-->D-->E-->F-->G-->H-->I-->J-->K-->L-->M"
	for _, id := range []string{"N", "O", "P", "Q"} {
		wide += "\n" + id + "[" + strings.Repeat("z", 64) + "]"
	}
	for _, graph := range []string{
		wide,
		"graph LR\nA --> B; A --> C",
		"graph TD;\nA-->B;\nB-->C;",
		"graph TD\n" + strings.Repeat("A --o ", 65) + "B",
		"graph LR\nA -->|pass| B --> C",
		"graph LR\nA<-->B-->C",
		"graph LR\nA -->|a| B[has | pipe]",
		"graph TD\nA -- retry --> B",
		"flowchart RL\nA --> B",
		"graph TD\nA -->",
		"graph TD\n" + strings.Repeat("A --- ", 65) + "B",
		"graph TD\nA & B & C & D & E --> F & G & H & I & J",
	} {
		if _, ok := inspectMermaid(graph); ok {
			t.Errorf("%q should be rejected before layout", graph)
		}
	}
}

func TestMermaidResizeKeepsArrows(t *testing.T) {
	screenApp(t)
	const body = "```mermaid\nflowchart LR\nA[Client application] <--> B[Backend server]\n```"
	var m markdownCache
	for _, width := range []int{45, 44, 43, 40, 45} {
		reply := m.lines(0, body, width)
		got := visibleLines(reply.rows)
		if width >= 44 {
			if !strings.Contains(got, "◄───▶") {
				t.Errorf("%d: %s", width, got)
			}
		} else if !strings.Contains(got, "<-->") {
			t.Errorf("%d: %s", width, got)
		}
	}
}

func TestMermaidEdgeIntegrity(t *testing.T) {
	screenApp(t)
	for _, tc := range []struct {
		graph string
		want  []string
	}{
		{"graph LR\nA-->B\nB-->A", []string{"└─┬─┘", "▲", "▶"}},
		{"graph TD\nA-->B\n  %% process [0,1)\nB-->C", []string{"│ C │", "▼"}},
		{"graph TD\nA -->|retry| A\nA -->|done| B", []string{"retry", "done"}},
		{"graph TD\nA -->|read| B\nA -->|write| B\nA -->|delete| B", []string{"read", "write", "delete"}},
		{"graph LR\nA -->|read| B\nA -->|write| B\nA -->|delete| B", []string{"read", "write", "delete"}},
	} {
		body := "```mermaid\n" + tc.graph + "\n```"
		var m markdownCache
		reply := checkPreview(t, &m, body, body, 80)
		sel := selection{runs: reply.runs, tip: cell{len(reply.rows), 0}}
		for _, want := range tc.want {
			if !strings.Contains(visibleLines(reply.rows), want) || !strings.Contains(sel.selected(), want) {
				t.Errorf("lost %q rendering %q:\n%s", want, tc.graph, visibleLines(reply.rows))
			}
		}
	}
}

func TestMermaidLossyLayout(t *testing.T) {
	for _, source := range []string{
		"erDiagram\nA ||--o{ B : owns\nA ||--o{ B : manages",
		"erDiagram\nUSER {\nstring \"user name\" PK\n}",
		"sequenceDiagram\nA<<-->>B: sync",
		"sequenceDiagram\ncreate participant D as Database\nA->>D: save",
		"graph LR\nA -->|yes| B\nA ---|yes| B",
		"graph LR\nA --> B\nA --- B",
		"graph LR\nA --> web-server",
		"graph TD\nA --> D\nC --- D",
		"sequenceDiagram\nA->B: ping\nB-->A: pong",
		"sequenceDiagram\nA->+B: start\nB-->-A: done",
		"sequenceDiagram\nA->> +B: start\nB-->> -A: done",
		"sequenceDiagram\nA->>B: first\nelse failed\nA->>B: second",
		"graph LR\nA --> B\nclass",
	} {
		if grid := renderMermaid(source, 80); grid != "" {
			t.Errorf("expected source for %q, got:\n%s", source, grid)
		}
	}
}
