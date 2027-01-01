package termui

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestWrappedInput(t *testing.T) {
	p := Panel{Prompt: true, WrapInput: true}
	value := strings.Repeat("long message 界 ", 20) + "END"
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
	if x != 3 || !strings.Contains(rows[y], "long message") {
		t.Fatal(rows, x, y)
	}
	for _, r := range rows {
		if ansi.StringWidth(r) > 23 {
			t.Fatal(r)
		}
	}
}

func TestReplaceChoicesPreservesPayer(t *testing.T) {
	const active = "codex:current"
	p := Panel{Filter: true, AllowNew: true, Choices: []Choice{{Label: "openai:first"}}}
	p.ReplaceChoices([]Choice{{Label: "openai:first"}, {Label: active}, {Label: "codex:old"}}, active)
	if p.Index != 1 {
		t.Fatal("active model not highlighted")
	}
	p.Key(Down)
	p.ReplaceChoices([]Choice{{Label: "openai:first"}, {Label: active}}, active)
	var chosen string
	p.Complete = func(_ int, text string) { chosen = text }
	p.Key(Enter)
	if chosen != "codex:old" {
		t.Fatal("refresh changed selection", chosen)
	}
}
