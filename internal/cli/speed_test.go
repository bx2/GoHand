package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/config"
	"gohand/internal/session"
	"gohand/internal/termui"
)

func TestSpeedControls(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width, u.screen.Height = 90, 30
	u.editor.Set("draft")
	check := func(speed string) {
		t.Helper()
		if u.c.Speed() != speed || u.a.Config.Speed() != speed || u.c.Effort != "high" || u.editor.Text != "draft" {
			t.Fatalf("wanted %s; UI=%s agent=%s effort=%s draft=%q", speed, u.c.Speed(), u.a.Config.Speed(), u.c.Effort, u.editor.Text)
		}
		u.finishLevelSave()
		saved, err := u.s.Config()
		if err != nil || saved.Speed() != speed {
			t.Fatalf("saved speed=%s, err=%v", saved.Speed(), err)
		}
	}
	check("standard")
	for _, step := range []struct{ key, speed, notice string }{
		{termui.Slower, "standard", "Already at minimum speed for this model"},
		{"\x1b'", "fast", ""}, {"\x1b.", "fast", ""}, {"\x1b,", "fast", ""},
		{termui.Faster, "ultrafast", ""},
		{termui.Faster, "ultrafast", "Already at maximum speed for this model"},
		{"\x1b;", "fast", ""},
	} {
		u.key(step.key)
		check(step.speed)
		if u.flash != step.notice {
			t.Fatalf("at %s: got %q, want %q", step.speed, u.flash, step.notice)
		}
	}
	u.submit("/speed")
	if u.panel == nil || !u.panel.Speed || u.panel.Index != 1 || u.panel.Choices[1].Hint != "current" {
		t.Fatal(u.panel)
	}
	u.key(termui.Faster)
	u.key(termui.Esc)
	check("fast")
	u.submit("/speed")
	u.key(termui.Faster)
	u.key(termui.Enter)
	check("ultrafast")
	u.submit("/speed turbo")
	check("ultrafast")
	u.cancel = func() {}
	u.key(termui.Slower)
	if u.c.Speed() != "fast" || u.a.Config.Speed() != "ultrafast" || !strings.Contains(ansi.Strip(u.footer()), "pending") {
		t.Fatal("expected only a preview", u.footer())
	}
	u.key(termui.Faster)
	u.cancel = nil
	u.finishWork(nil, false)
	check("ultrafast")
	u.submit("/status")
	if !strings.Contains(visibleLines(u.conversation()), "speed: ultrafast") {
		t.Fatal(visibleLines(u.conversation()))
	}
	settings, err := config.Load()
	if err != nil || settings["service_tier"] != nil {
		t.Fatal(settings, err)
	}
	u.submit("/speed standard")
	check("standard")
	u.key(termui.Lower)
	if u.c.Effort != "medium" || u.c.Speed() != "standard" {
		t.Fatal("effort and speed must be independent")
	}
}

func TestPersistentSpeedLimit(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.screen.Width = 90
	u.submit("/model " + config.PersistentModel + " persistent")
	u.key(termui.Faster)
	u.key(termui.Faster)
	if !u.c.Persistent() || u.c.Speed() != "fast" || !strings.Contains(ansi.Strip(u.footer()), "Already at maximum speed for this model") {
		t.Fatal(ansi.Strip(u.footer()))
	}
	u.key(termui.Slower)
	if u.c.Speed() != "standard" || u.flash != "" {
		t.Fatal(ansi.Strip(u.footer()))
	}
}

func TestSpeedFooter(t *testing.T) {
	u := screenApp(t)
	u.c.Provider, u.c.Model, u.c.Effort = config.Responses, config.DefaultModel, "high"
	if strings.ContainsAny(ansi.Strip(u.footer()), "⚡🚀") {
		t.Fatal("unexpected speed badge on startup")
	}
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, light := range []bool{false, true} {
			palette(light)
			for speed, badge := range map[string]string{"fast": fastColor + "⚡", "ultrafast": ultraColor + "🚀"} {
				u.c.Tier = speed
				for _, width := range []int{10, 20, 40, 80, 120} {
					u.screen.Width = width
					line := u.footer()
					if ansi.StringWidth(line) > width || strings.Contains(line, "fast") || !strings.Contains(line, badge+reset) {
						t.Errorf("width %d: %q", width, line)
					}
					if noColor != "" && strings.Contains(line, "\x1b[38;") {
						t.Errorf("color despite NO_COLOR: %q", line)
					}
				}
			}
		}
	}
}

func TestSpeedFlagAndResume(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.submit("/speed fast")
	for _, args := range [][]string{{"--speed=turbo"}, {"--speed", ""}, {"--speed", "status"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--speed", "ultrafast", "-p", "task"}, "ultrafast"},
		{[]string{"--speed=standard", "--effort", "low"}, "standard"},
		{[]string{"--persistent", "--speed", "fast"}, "fast"},
		{[]string{"--persistent", "--speed", "ultrafast"}, ""},
		{[]string{"--provider", "openrouter", "--speed", "fast"}, ""},
	} {
		o, err := parse(tt.args)
		if err != nil {
			t.Fatal(err)
		}
		o.dir, o.settings = u.c.Dir, u.opts.settings
		for _, s := range []session.Session{{}, u.s} {
			if s.ID != "" && o.flags["provider"] != nil {
				continue // a resume ignores provider overrides
			}
			c, err := o.resolved(s)
			if (err != nil) != (tt.want == "") || err == nil && c.Speed() != tt.want {
				t.Errorf("%q resumed=%t got speed=%s err=%v", tt.args, s.ID != "", c.Speed(), err)
			}
		}
	}
	u.submit("/new")
	if u.c.Speed() != "standard" {
		t.Fatalf("/new inherited previous speed: %s", u.c.Speed())
	}
	u.submit("/model " + config.PersistentModel)
	u.submit("/speed")
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[1].Label != "fast" {
		t.Fatal(u.panel)
	}
}
