// Package obj handles open-ended JSON, in particular provider-native transcript
// items. Unknown fields must survive a round trip through transcript.json.
package obj

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"unicode/utf8"
)

type Object map[string]any

func As(v any) Object {
	switch v := v.(type) {
	case Object:
		return v
	case map[string]any:
		return v
	}
	return nil
}

func (o Object) Get(k string) Object    { return As(o[k]) }
func (o Object) String(k string) string { v, _ := o[k].(string); return v }
func (o Object) Bool(k string) bool     { v, _ := o[k].(bool); return v }
func (o Object) Int(k string) int       { return int(o.Number(k)) }
func (o Object) Number(k string) float64 {
	switch v := o[k].(type) {
	case int:
		return float64(v)
	case float64:
		return v
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func (o Object) Objects(k string) []Object {
	switch v := o[k].(type) {
	case []Object:
		return v
	case []any:
		a := make([]Object, 0, len(v))
		for _, i := range v {
			if item := As(i); item != nil {
				a = append(a, item)
			}
		}
		return a
	}
	return nil
}

func (o Object) Pick(keys ...string) Object {
	r := Object{}
	for _, k := range keys {
		if v, ok := o[k]; ok {
			r[k] = v
		}
	}
	return r
}

func (o Object) With(other Object) Object {
	r := make(Object, len(o)+len(other))
	maps.Copy(r, o)
	maps.Copy(r, other)
	return r
}

func (o Object) Without(keys ...string) Object {
	r := maps.Clone(o)
	for _, k := range keys {
		delete(r, k)
	}
	return r
}

// JSON doesn't HTML-escape shell commands or XML tags intended for a model.
func JSON(v any, indent string) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if indent != "" {
		e.SetIndent("", indent)
	}
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func Compact(v any) string { b, _ := JSON(v, ""); return strings.TrimSuffix(string(b), "\n") }

// Spaced matches the separator spacing used for inline JSON in harness notes.
func Spaced(v any) string {
	s := Compact(v)
	var b strings.Builder
	quoted, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		b.WriteByte(c)
		switch {
		case escaped:
			escaped = false
		case c == '\\':
			escaped = true
		case c == '"':
			quoted = !quoted
		case !quoted && (c == ',' || c == ':'):
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func Truncate(s string, n int, marker string) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	// Keep only the two displayed slices; a full []rune copy can dwarf
	// the output limit. Decode from the end to avoid rescanning the middle.
	end := len(s)
	for range n - n/2 {
		_, size := utf8.DecodeLastRuneInString(s[:end])
		end -= size
	}
	return Clip(s, n/2) + marker + s[end:]
}
