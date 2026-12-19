package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/config"
	"gohand/internal/termui"
)

func TestEffortIcons(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 90, 30
	u.submit("/model gpt-6.1-terra low")
	u.submit("/speed fast")
	u.submit("/effort")
	want := []string{"⊘  off", "◔  low", "◑  medium", "◕  high", "●  xhigh", "◉  max"}
	if u.panel == nil || !u.panel.Effort || len(u.panel.Choices) != len(want) || u.panel.Index != 1 || u.panel.Choices[1].Hint != "current" {
		t.Fatal(u.panel)
	}
	for i, row := range u.panel.Choices {
		if row.Label != want[i] {
			t.Errorf("choice %d: got %q, want %q", i, row.Label, want[i])
		}
	}
	u.key(termui.Lower)
	u.key(termui.Enter)
	for i, level := range config.Levels {
		if i > 0 {
			u.key(termui.Raise)
		}
		icon, _, _ := strings.Cut(want[i], " ")
		if line := ansi.Strip(u.footer()); !strings.HasPrefix(line, "  gpt-6.1-terra · "+icon+" · ⚡   ") {
			t.Errorf("%s: %q", level, line)
		}
		u.finishLevelSave()
		saved, err := u.s.Config()
		if err != nil || u.c.Effort != level || u.a.Config.Effort != level || saved.Effort != level {
			t.Fatalf("expected %s, got UI %q, agent %q, saved %q: %v", level, u.c.Effort, u.a.Config.Effort, saved.Effort, err)
		}
	}
	u.submit("/model " + config.PersistentModel + " persistent")
	u.submit("/effort")
	if u.panel == nil || len(u.panel.Choices) != 6 || u.panel.Choices[0].Label != "◔  low" || u.panel.Choices[5].Label != "∞  persistent" {
		t.Fatal(u.panel)
	}
	u.key(termui.Esc)
	u.flash = ""
	if line := ansi.Strip(u.footer()); !strings.Contains(line, " · ∞ · ⚡") || strings.Contains(line, "persistent") {
		t.Fatal(line)
	}
	u.submit("/effort low")
	u.key(termui.Lower)
	if u.c.Effort != "low" || u.flash != "Already at minimum reasoning effort for this model" {
		t.Fatal(u.c.Effort, u.flash)
	}
}

func TestMaximumEffortNotice(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	for model, level := range map[string]string{"gpt-6.1-terra": "max", config.PersistentModel: "persistent"} {
		u.submit("/model " + model + " " + level)
		u.key(termui.Raise)
		if u.c.Effort != level || u.flash != "Already at maximum reasoning effort for this model" {
			t.Errorf("%s: effort %q, notice %q", model, u.c.Effort, u.flash)
		}
	}
}

func TestEffortToggleAndFixedModels(t *testing.T) {
	u := sessionApp(t, config.OpenRouter)
	u.screen.Width, u.screen.Height = 90, 30
	u.submit("/model amazon/nova-2-lite-v1 high")
	u.submit("/effort")
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "⊘  off" || u.panel.Choices[1].Label != "◕  on" {
		t.Fatal(u.panel)
	}
	u.key(termui.Esc)
	for _, model := range []string{"aion-labs/aion-2.0", "openai/gpt-5-pro"} {
		u.submit("/model " + model)
		u.flash = ""
		if got := ansi.Strip(u.footer()); !strings.HasPrefix(got, "  "+model+"   ? for shortcuts") {
			t.Errorf("fixed effort should have no icon or separator: %q", got)
		}
	}
}
