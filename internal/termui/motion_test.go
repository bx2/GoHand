package termui

import (
	"strings"
	"testing"
)

func TestLongGraphemeMotion(t *testing.T) {
	var e Editor
	s := strings.Repeat("界", 2048)
	e.Set("pré " + s + "  \n\n  ")
	e.Key("\x1bb")
	if e.Before() != "pré " {
		t.Fatal(e.At)
	}
	e.Set("α [Pasted text #3 +10 lines] ")
	e.Key("\x1bb")
	if e.Before() != "α " {
		t.Fatal(e.At)
	}
	e.Set("e\u0301界文\nabc")
	e.Key(Up)
	if e.Before() != "e\u0301界" {
		t.Fatal(e.At)
	}
	e.Set(s + "z\n" + s)
	e.Key(Up)
	if e.Before() != s {
		t.Fatal(e.At)
	}
}
