// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Tests for the Render entry point: blank input, fallback dispatch,
// ABOUTME: styled/plain parity, determinism, and UTF-8 validity of output.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// assertSpanPlainParity checks the API invariant: concatenating each styled
// line's span texts equals the corresponding plain line.
func assertSpanPlainParity(t *testing.T, art Art) {
	t.Helper()
	if len(art.Lines) != len(art.PlainLines) {
		t.Fatalf("styled/plain line counts differ: %d vs %d", len(art.Lines), len(art.PlainLines))
	}
	for i, line := range art.Lines {
		var b strings.Builder
		for _, span := range line {
			b.WriteString(span.Text)
		}
		if b.String() != art.PlainLines[i] {
			t.Errorf("line %d: spans %q != plain %q", i, b.String(), art.PlainLines[i])
		}
	}
}

// renderAt mirrors the upstream test helper's use of render with a width cap.
func renderAt(t *testing.T, src string, width int) Art {
	t.Helper()
	art, ok := Render(src, Options{MaxWidth: width})
	if !ok && (art.FallbackReason == FallbackNone || len(art.Lines) != 0 || len(art.PlainLines) != 0) {
		t.Fatalf("invalid fallback for %q", src)
	}
	assertSpanPlainParity(t, art)
	return art
}

// plain mirrors the upstream plain() helper: max width 120, lines joined
// with \n (mermaid.rs:3649).
func plain(t *testing.T, src string) string {
	t.Helper()
	return strings.Join(renderAt(t, src, 120).PlainLines, "\n")
}

func TestNoFallbackDrawing(t *testing.T) {
	for _, src := range []string{"", "   ", "gantt\n title Plan", strings.Repeat("z", 4096) + strings.Repeat("\n", 4096)} {
		art, ok := Render(src, Options{MaxWidth: 80})
		if ok || len(art.Lines) != 0 || len(art.PlainLines) != 0 {
			t.Fatal("expected no drawing")
		}
	}
}

// Go-specific: identical source and options give byte-identical output.
func TestRenderDeterministic(t *testing.T) {
	src := "graph TD\nA --> B"
	a := renderAt(t, src, 40)
	b := renderAt(t, src, 40)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("renders differ:\n%#v\n%#v", a, b)
	}
}

// Go-specific: every output line and span is valid UTF-8.
func TestRenderOutputValidUTF8(t *testing.T) {
	srcs := []string{
		"graph TD\nA[Plan]",
		"graph TD\nA[日本語テキスト]",
		"graph TD\nA[\xff]",
	}
	for _, src := range srcs {
		for _, width := range []int{0, 10, 40, 120} {
			art := renderAt(t, src, width)
			for _, l := range art.PlainLines {
				if !utf8.ValidString(l) {
					t.Errorf("invalid UTF-8 plain line %q (src %q width %d)", l, src, width)
				}
			}
			for _, line := range art.Lines {
				for _, span := range line {
					if !utf8.ValidString(span.Text) {
						t.Errorf("invalid UTF-8 span %q (src %q width %d)", span.Text, src, width)
					}
				}
			}
		}
	}
}

func TestTrailingUnicodeSpaceParity(t *testing.T) {
	art, ok := Render("graph TD\nA -->|\"yes&#160;\"| B", Options{MaxWidth: 80})
	if !ok {
		t.Fatal("expected diagram")
	}
	assertSpanPlainParity(t, art)
}

func BenchmarkRendererWork(b *testing.B) {
	repeated := strings.Repeat("A;", 1<<19)
	label := strings.Repeat("x", 1<<16)
	var fanout strings.Builder
	fanout.WriteString("graph LR\nA-->|" + label + "|B1")
	for i := 2; i < maxNodes; i++ {
		fmt.Fprintf(&fanout, "&B%d", i)
	}
	// Repeated destinations leave no unique stem for each edge label.
	ambiguous := "graph TD\nA-->|" + label + "|B" + strings.Repeat("&B", maxEdges-1)
	for _, tc := range []struct {
		name, src string
		want      FallbackReason
	}{
		{"unsupported", "bogus\n" + repeated, FallbackUnsupported},
		{"repeated", "graph TD\n" + repeated, FallbackNone},
		{"fanout", fanout.String(), FallbackNone},
		{"ambiguous-fanout", ambiguous, FallbackUnsupported},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				art, ok := Render(tc.src, Options{MaxWidth: 80})
				if ok != (tc.want == FallbackNone) || art.FallbackReason != tc.want {
					b.Fatalf("ok=%t, fallback=%d, want fallback=%d", ok, art.FallbackReason, tc.want)
				}
			}
		})
	}
}
