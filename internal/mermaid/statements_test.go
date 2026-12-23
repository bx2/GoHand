// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Tests for the shared statement-splitting primitives used by all
// ABOUTME: diagram parsers: splitSource, nextStatement, skipSpaces.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import (
	"reflect"
	"testing"
)

func TestSplitStatements(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []string
	}{
		{"single statement", "A --> B", []string{"A --> B"}},
		{"semicolons split", "A;B; C", []string{"A", "B", "C"}},
		{"statement trimmed", "  A  ;  B  ", []string{"A", "B"}},
		{"empty statements dropped", "  ;  ; ", nil},
		{"empty line", "", nil},
		{"comment drops rest of line", "A --> B %% comment; D", []string{"A --> B"}},
		{"full-line comment", "%% comment", nil},
		{"comment flushes pending statement", "A;B %% c", []string{"A", "B"}},
		{"single percent is literal", "A%B", []string{"A%B"}},
		{"trailing percent is literal", "A%", []string{"A%"}},
		{"quotes protect semicolon", `A["wait; done"]`, []string{`A["wait; done"]`}},
		{"quotes protect comment", `A["wait; 50%% done"]`, []string{`A["wait; 50%% done"]`}},
		{"quote close then split", `"x";y`, []string{`"x"`, "y"}},
		{"unterminated quote runs to end", `A["foo; bar`, []string{`A["foo; bar`}},
		{"comment after quote closes", `A["x"] %% c`, []string{`A["x"]`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out []string
			parts := splitSource(tc.line)
			if parts.header != "" {
				out = append(out, parts.header)
			}
			for st := range parts.each {
				out = append(out, st)
			}
			if !reflect.DeepEqual(out, tc.want) {
				t.Errorf("splitStatements(%q) = %#v, want %#v", tc.line, out, tc.want)
			}
		})
	}
}

func TestStatementBoundaries(t *testing.T) {
	s := splitSource("%% skip\r\ngraph TD; A %% skip;B\nC[\"x;y\"]\nD")
	if s.header != "graph TD" {
		t.Fatal(s.header)
	}
	var got []string
	for st := range s.each {
		got = append(got, st)
	}
	if !reflect.DeepEqual(got, []string{"A", `C["x;y"]`, "D"}) {
		t.Fatal(got)
	}
}

func TestSkipSpaces(t *testing.T) {
	cases := []struct {
		name  string
		chars string
		start int
		want  int
	}{
		{"skips spaces", "  a", 0, 2},
		{"skips tabs", "\t\t a", 0, 3},
		{"stops at non-space", "a  ", 0, 0},
		{"empty input", "", 0, 0},
		{"start past end", "a", 5, 5},
		{"mid-string", "a  b", 1, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := skipSpaces([]rune(tc.chars), tc.start)
			if got != tc.want {
				t.Errorf("skipSpaces(%q, %d) = %d, want %d", tc.chars, tc.start, got, tc.want)
			}
		})
	}
}
