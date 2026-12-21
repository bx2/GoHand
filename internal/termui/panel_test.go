package termui

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestWrappedDecisionInput(t *testing.T) {
	p := Panel{Prompt: true, WrapInput: true}
	value := strings.Repeat("long decision 界 ", 20) + "END"
	p.Input.Set(value)
	rows, x, y := p.Rows(23, 9, "", "", "")
	if !strings.HasSuffix(rows[y], "END") || x >= 23 || strings.Contains(rows[y], "…") {
		t.Fatal(rows, x, y)
	}
	p.Key(Up)
	p.Key("!")
	p.Key(Down)
	if !strings.HasSuffix(p.Input.Text, "END") || strings.ReplaceAll(p.Input.Text, "!", "") != value {
		t.Fatal(p.Input.Text)
	}
	p.Key("\x01")
	rows, x, y = p.Rows(23, 9, "", "", "")
	if x != 3 || !strings.Contains(rows[y], "long decision") {
		t.Fatal(rows, x, y)
	}
	for _, r := range rows {
		if ansi.StringWidth(r) > 23 {
			t.Fatal(r)
		}
	}
}
