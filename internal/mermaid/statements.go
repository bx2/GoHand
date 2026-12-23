// Modified by GoHand from mermaidtext a6b0c76; see THIRD_PARTY_NOTICES.md.
// ABOUTME: Statement-splitting primitives shared by all diagram parsers:
// ABOUTME: semicolon separation, %% comments, and double-quote protection.
// Derived from crates/codegen/xai-grok-markdown/src/mermaid.rs in
// https://github.com/xai-org/grok-build at commit
// b189869b7755d2b482969acf6c92da3ecfeffd36 (Apache-2.0). See THIRD_PARTY_NOTICES.md.

package mermaid

import "strings"

// Keep only the header and the unread source. Unsupported headers and parsers
// hitting their own limits never need to tokenize the rest of the diagram.
type sourceStatements struct{ header, body string }

func splitSource(src string) sourceStatements {
	header, body := nextStatement(src)
	return sourceStatements{header, body}
}

func (s sourceStatements) each(yield func(string) bool) {
	for s.body != "" {
		var st string
		st, s.body = nextStatement(s.body)
		if st != "" && !yield(st) {
			return
		}
	}
}

// Semicolons and %% comments are literal inside double quotes. Quoting
// ends at the physical line boundary even when the closing quote is missing.
func nextStatement(src string) (string, string) {
	start := 0
	quoted := false
	for i := 0; i < len(src); i++ {
		end := i
		switch {
		case src[i] == '\n':
			quoted = false
		case src[i] == '"':
			quoted = !quoted
			continue
		case quoted:
			continue
		case strings.HasPrefix(src[i:], "%%"):
			if n := strings.IndexByte(src[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(src) - 1
			}
		case src[i] != ';':
			continue
		}
		if st := strings.TrimSpace(src[start:end]); st != "" {
			return st, src[i+1:]
		}
		start = i + 1
	}
	return strings.TrimSpace(src[start:]), ""
}

// skipSpaces returns the first index at or after i that is not a space or
// tab (mermaid.rs:378).
func skipSpaces(chars []rune, i int) int {
	for i < len(chars) && (chars[i] == ' ' || chars[i] == '\t') {
		i++
	}
	return i
}
