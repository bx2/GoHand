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

func TestWrappedPendingChoices(t *testing.T) {
	p := Panel{Checked: make([]bool, 3), Title: "Pending decisions [1]", Choices: []Choice{{Label: "Q4 Double-click this paragraph to start a new branch", Hint: "D21 Make the transition into a topic branch visually unmistakable so users immediately know where they are."}, {Label: "Second topic"}, {Label: "Last topic"}}}
	render := func(h int) string {
		rows, _, _ := p.Rows(44, h, "", "", "")
		if len(rows) > h {
			t.Fatal(rows)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > 44 || strings.Contains(row, "…") {
				t.Fatal(row)
			}
		}
		return strings.Join(strings.Fields(ansi.Strip(strings.Join(rows, " "))), " ")
	}
	full := render(20)
	for _, want := range []string{p.Choices[0].Label, p.Choices[0].Hint, "Second topic", "Last topic"} {
		if !strings.Contains(full, want) {
			t.Fatal(full)
		}
	}
	render(7)
	p.Key(PgDn)
	if !strings.Contains(render(7), "they are.") || p.Index != 0 {
		t.Fatal(render(7))
	}
	p.Key(Down)
	p.Key(Down)
	if !strings.Contains(render(7), "❯ [ ] Last topic") {
		t.Fatal(render(7))
	}
}
