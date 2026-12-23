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
