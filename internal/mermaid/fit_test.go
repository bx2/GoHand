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
