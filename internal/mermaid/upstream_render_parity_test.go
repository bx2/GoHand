// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Byte-for-byte render parity against the upstream
// ABOUTME: mermaid.rs, pinned by the goldens in testdata/upstream-renders/.
// Each <case>.w<N>.txt is the plain-line output of mermaid.rs
// (grok-build b189869) rendering <case>.mmd at max width N (0 = unbounded),
// produced by wrapping the upstream file with a minimal ratatui stub and
// unicode-width 0.2.0.

package mermaid

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRenderMatchesUpstreamGoldens(t *testing.T) {
	goldens, err := filepath.Glob(filepath.Join("testdata", "upstream-renders", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(goldens) == 0 {
		t.Fatal("no goldens found")
	}
	for _, golden := range goldens {
		name := filepath.Base(golden)
		base, widthPart, ok := strings.Cut(strings.TrimSuffix(name, ".txt"), ".w")
		if !ok {
			t.Fatalf("golden %s: name must be <case>.w<N>.txt", name)
		}
		width, err := strconv.Atoi(widthPart)
		if err != nil {
			t.Fatalf("golden %s: bad width: %v", name, err)
		}
		t.Run(base+".w"+widthPart, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("testdata", "upstream-renders", base+".mmd"))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			art, ok := Render(string(src), Options{MaxWidth: width})
			if strings.HasPrefix(string(want), "╭ mermaid:") {
				if ok || len(art.PlainLines) != 0 {
					t.Fatal("expected source fallback")
				}
				return
			}
			if !ok {
				t.Fatal("expected a drawing")
			}
			var b strings.Builder
			for _, line := range art.PlainLines {
				b.WriteString(line)
				b.WriteByte('\n')
			}
			if got := b.String(); got != string(want) {
				t.Errorf("render diverges from upstream\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
