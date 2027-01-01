package mermaid

import (
	"strings"
	"testing"
)

func TestFitGroupedFlowcharts(t *testing.T) {
	for _, source := range []string{`graph LR
    P[Producer]
    S[(File storage)]

    subgraph StreamOps
        A[HTTP API]
        Q[(Durable queue)]
        W[Workers]
        A --> Q
        Q --> W
    end

    subgraph ClickHouse
        ST[(Staging tables)]
        PR[(Production tables)]
        ST -->|Verify and publish| PR
    end

    P -->|Files| S
    P -->|File notifications| A
    W -->|SQL commands| ST
    S -->|File contents| ST`, `flowchart LR
    P["Producer"]
    S[("File storage<br/>S3 / HTTP / Local")]

    subgraph SO["StreamOps"]
        A["HTTP API"]
        Q[("Durable queue")]
        W["Workers"]
        A --> Q --> W
    end

    subgraph CH["ClickHouse"]
        ST[("Staging tables")]
        PR[("Production tables")]
        ST -->|Verify & move partitions| PR
    end

    P -->|① Files| S
    P -->|② File names| A
    W -->|③ SQL commands| CH
    S ==>|④ File contents| ST`} {
		original, _ := Render(source, Options{MaxWidth: 96})
		narrow, _ := Render(source, Options{MaxWidth: 1, TryAlternate: true})
		below, ok := Render(source, Options{MaxWidth: narrow.RequiredWidth - 1, TryAlternate: true})
		if ok || below.FallbackReason != FallbackTooWide || below.RequiredWidth != narrow.RequiredWidth {
			t.Fatalf("wrong cutoff: %+v", below)
		}
		if original.RequiredWidth <= 96 || narrow.RequiredWidth <= 1 || narrow.RequiredWidth > 96 {
			t.Fatal("unexpected layout widths")
		}
		for _, width := range []int{narrow.RequiredWidth, 96, original.RequiredWidth} {
			art, ok := Render(source, Options{MaxWidth: width, TryAlternate: true})
			got := strings.Join(art.PlainLines, "\n")
			if !ok || maxLineWidth(art.PlainLines) > width || strings.Contains(got, "▶") != (width == original.RequiredWidth) {
				t.Fatalf("width %d: %s", width, got)
			}
			if width < original.RequiredWidth {
				for _, label := range []string{"ClickHouse", "StreamOps", "File contents", "SQL commands"} {
					if !strings.Contains(got, label) {
						t.Fatalf("missing %s: %s", label, got)
					}
				}
			}
		}
	}
}

func TestConvergingLabels(t *testing.T) {
	for _, edges := range []string{"A -->|yes| C; B -->|no| C", "B -->|no| C; A -->|yes| C"} {
		art, ok := Render("graph TD; A; B; "+edges, Options{})
		got := strings.Join(art.PlainLines, "\n")
		if !ok || !strings.Contains(got, "│yes") || !strings.Contains(got, "│no") || strings.Index(got, "yes") > strings.Index(got, "no") {
			t.Fatal(got)
		}
	}
	for _, source := range []string{"graph TD; A[Long source one] -->|yes| C; B[Long source two] -->|no| C", "graph TD; A[Long source one] -->|yes| C; B[Long source two] -->|no| C; D -->|ok| C"} {
		art, ok := Render(source, Options{MaxWidth: 30, TryAlternate: true})
		got := strings.Join(art.PlainLines, "\n")
		if !ok || !strings.Contains(got, "▶") || !strings.Contains(got, "yes") || !strings.Contains(got, "no") || strings.Contains(source, "|ok|") && !strings.Contains(got, "ok") {
			t.Fatal(got)
		}
	}
}

func TestAmbiguousBranchFallback(t *testing.T) {
	if art, ok := Render("graph TD; A -->|read| B; A -->|write| B", Options{MaxWidth: 80, TryAlternate: true}); ok || art.RequiredWidth != 0 {
		t.Fatalf("ambiguous labels: %+v", art)
	}
}

func TestOversizeNotFixedByWidening(t *testing.T) {
	art, ok := Render("sequenceDiagram\n A->>B: "+strings.Repeat("x", 300000), Options{MaxWidth: 80})
	if ok || art.RequiredWidth != 0 || art.FallbackReason != FallbackOversize {
		t.Fatal(art.FallbackReason, art.RequiredWidth)
	}
}

func TestFanOutLabelSpacing(t *testing.T) {
	const source = "flowchart LR; A -->|longlabel| B; A -->|no| C"
	art, ok := Render(source, Options{MaxWidth: 18, TryAlternate: true})
	if !ok {
		if art.RequiredWidth <= 18 {
			t.Fatal(art.RequiredWidth)
		}
		art, ok = Render(source, Options{MaxWidth: art.RequiredWidth, TryAlternate: true})
	}
	got := strings.Join(art.PlainLines, "\n")
	if !ok || !strings.Contains(got, "longlabel") || !strings.Contains(got, "no") {
		t.Fatal(got)
	}
}

func TestForkBeforeJoin(t *testing.T) {
	const source = `flowchart LR
    OA["api.openai.com /models"] --> F1["/model picker, fetches live every run"]
    OR["openrouter.ai /models"] --> F1
    CU["custom endpoint /models"] --> F1
    F1 --> NONE["results kept in memory only, discarded"]
    NONE --> C1["picker model list"]

    OA --> F2["DiscoverPlanModels at session start"]
    F2 --> S1[("models.json")]
    CAT["public catalog URL"] --> F3["check command"]
    F3 --> S1
    S1 --> C2["context window and pricing during chat"]
    S1 -. "fallback IDs" .-> C1
    S2["bundled catalog in binary"] --> C1
`

	for _, dir := range []string{"LR", "RL", "TD", "BT"} {
		diagram := strings.Replace(source, "LR", dir, 1)
		art, ok := Render(diagram, Options{})
		got := strings.Join(art.PlainLines, "\n")
		if !ok || strings.Count(got, "fallback IDs") != 1 || !strings.Contains(got, "models.json") {
			t.Fatalf("%s: %s", dir, got)
		}
		if dir == "TD" && !strings.Contains(got, "╎fallback IDs") {
			t.Fatal(got)
		}
		if dir == "LR" && !strings.Contains(got, "┴╌╌╌╌╌╌╌╌╌╌╌╌") {
			t.Fatal(got)
		}
	}
	opts := Options{MaxWidth: 1, TryAlternate: true}
	narrow, _ := Render(source, opts)
	opts.MaxWidth = narrow.RequiredWidth
	if _, ok := Render(source, opts); narrow.FallbackReason != FallbackTooWide || !ok {
		t.Fatalf("bad resize hint: %+v", narrow)
	}
}

func TestCompactForkLabel(t *testing.T) {
	for _, edges := range []string{"A --> B; A -->|read| C; D --> C", "A -->|read| C; A --> B; D --> C"} {
		art, ok := Render("graph LR; A; B; C; D; "+edges, Options{})
		got := strings.Join(art.PlainLines, "\n")
		if !ok || !strings.Contains(got, " read │") || !strings.Contains(got, "┴─────┐") {
			t.Fatal(got)
		}
	}
}

func TestForkWithSelfLabelFallback(t *testing.T) {
	const src = `graph LR
    D --> C
    A --> B["123456789012345678901234 123456789012345678901234 end"]
    A -->|read| C
    A -->|retry| A`
	if art, ok := Render(src, Options{}); ok || art.FallbackReason != FallbackUnsupported {
		t.Fatalf("overlapping self label: %+v", art)
	}
}

func TestGroupedForkWithLabeledJoin(t *testing.T) {
	const source = `
flowchart TB
    subgraph live["LIVE PATH, repeated on every /model run, nothing saved"]
        direction LR
        P["You run /model"] --> Q["Fetch model lists from every provider you have credentials for"]
        Q --> R["Show picker"]
        R --> X["Lists thrown away"]
    end
    subgraph cached["CACHED PATH, saved to disk, runs at other times"]
        direction LR
        A1["Session start, ChatGPT plan accounts"] --> M[("models.json")]
        A2["check command, public catalog"] --> M
    end
    M --> W["Context windows and pricing used during chat"]
    M -. "only as fallback IDs" .-> R
    B["Bundled catalog compiled into the binary"] -. "fallback IDs" .-> R
    style live fill:#fdecea,stroke:#c62828
    style cached fill:#e8f5e9,stroke:#2e7d32
    style X fill:#ffcdd2,stroke:#c62828`
	for _, src := range []string{source, strings.Replace(source, `M -. "only as fallback IDs" .-> R
    B["Bundled catalog compiled into the binary"] -. "fallback IDs" .-> R`, `B["Bundled catalog compiled into the binary"] -. "fallback IDs" .-> R
    M -. "only as fallback IDs" .-> R`, 1)} {
		opts := Options{MaxWidth: 80, TryAlternate: true}
		narrow, _ := Render(src, opts)
		opts.MaxWidth = narrow.RequiredWidth
		art, ok := Render(src, opts)
		got := strings.Join(art.PlainLines, "\n")
		if narrow.FallbackReason != FallbackTooWide || opts.MaxWidth > 89 || !ok || !strings.Contains(got, "╎fallback IDs") || !strings.Contains(got, "only as fallback IDs╎│") {
			t.Fatalf("width %d: %s", opts.MaxWidth, got)
		}
	}
}

func TestLeftForkLabelWidth(t *testing.T) {
	const src = `graph TD
 D[123456789012345678901234] -->|x| C[123456789012345678901234]
 A[123456789012345678901234] --> B[123456789012345678901234]
 A -->|abcdefghijklmnopqrstuvwxyz12| C`
	art, ok := Render(src, Options{})
	width := 0
	for _, line := range art.PlainLines {
		width = max(width, stringWidth(strings.TrimRight(line, " ")))
	}
	if hint, fits := Render(src, Options{MaxWidth: width}); !ok || !fits {
		t.Fatalf("visible width %d, required %d: %v", width, hint.RequiredWidth, art.PlainLines)
	}
}

func TestMixedForkLabelCellOverflow(t *testing.T) {
	const src = "graph TD; A --> B; A -->|yes| C; D -->|\U0001F468\u200d\U0001F469\u200d\U0001F467 deny| C"
	if art, ok := Render(src, Options{RejectCombiningMarks: true}); ok || art.FallbackReason != FallbackUnsupported {
		t.Fatalf("expected source fallback, got %+v", art)
	}
}
